package x

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"packages/logger"
	"packages/mongodb"
	"path/filepath"
	"requester/activities"
	"requester/llmtokens"
	"requester/types"
	"requester/workflows"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.mongodb.org/mongo-driver/bson"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"packages/pocket"
)

// Set application name
var RequesterAppName = "requester"

func ensureTemporalNamespaceExists(opts *client.Options, l *zerolog.Logger) {
	grpcClient, err := grpc.Dial(opts.HostPort, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock()) //Replace with your Temporal Server host and port
	if err != nil {
		l.Fatal().Err(err).Msg("unable to create a Temporal GRPC Client")
	}
	defer func(grpcClient *grpc.ClientConn) {
		e := grpcClient.Close()
		if e != nil {
			l.Error().Err(e).Msg("unable to close a Temporal GRPC Client")
		}
	}(grpcClient)

	// Make register namespace request
	namespaceRegistry := workflowservice.NewWorkflowServiceClient(grpcClient)
	namespaceRequest := &workflowservice.RegisterNamespaceRequest{
		Namespace:                        opts.Namespace,
		WorkflowExecutionRetentionPeriod: &durationpb.Duration{Seconds: int64(1 * 24 * 60 * 60)},
	}

	// Try to register namespace
	_, err = namespaceRegistry.RegisterNamespace(context.Background(), namespaceRequest)
	if err != nil {
		grpcStatus := status.Convert(err)

		// If already exist error, ignore, else return error
		if grpcStatus.Code() != codes.AlreadyExists {
			l.Fatal().Err(err).Msg("Temporal Namespace registration failed")
		}
		l.Info().Str("Namespace", opts.Namespace).Msg("Namespace already exists")
	} else {
		l.Info().Str("Namespace", opts.Namespace).Msg("Namespace created successfully")
	}
}

func Initialize() *types.App {
	// get App config
	cfg := LoadConfigFile()
	// initialize logger
	l := InitLogger(cfg)

	// initialize mongodb (main application database)
	m := mongodb.NewClient(cfg.MongodbUri, []string{
		types.TaskCollection,
		types.InstanceCollection,
		types.PromptsCollection,
		types.ResponseCollection,
	}, l)

	// Separate client for the external models/providers database (a different
	// database from the main app DB).
	if cfg.ExternalMongodbUri == "" {
		l.Fatal().Msg("external_mongodb_uri is required to load external models/providers")
	}
	externalMongoDb := mongodb.NewClient(cfg.ExternalMongodbUri, []string{
		types.ExternalModelsCollection,
		types.ExternalProvidersCollection,
	}, l)

	// Provider keys named by an external provider's auth_token_id live in
	// OpenBao at secret/data/llm-tokens/testbench/<id>. The requester reads them
	// with Kubernetes auth as BAO_ROLE; both variables are required.
	baoAddr, baoRole := os.Getenv("BAO_ADDR"), os.Getenv("BAO_ROLE")
	if baoAddr == "" || baoRole == "" {
		l.Fatal().Msg("BAO_ADDR and BAO_ROLE are required to read provider keys from OpenBao")
	}
	llmTokenResolver, err := llmtokens.NewOpenBaoResolver(context.Background(), baoAddr, baoRole, l)
	if err != nil {
		l.Fatal().Err(err).Msg("Invalid OpenBao configuration")
	}
	l.Info().Str("bao_addr", baoAddr).Str("bao_role", baoRole).Msg("OpenBao provider-key resolver configured")

	// Cache the active external model/provider bindings at startup. The manager
	// decides which models are active; the requester refreshes the resolved
	// bindings so relays do not query model/provider metadata per request.
	externalBindings, err := loadExternalBindings(externalMongoDb, l)
	if err != nil {
		l.Fatal().Err(err).Msg("failed to load external bindings")
	}

	// Create the Pocket Network client
	nodeConfig := pocket.FullNodeConfig{
		RpcURL:     cfg.PocketRpc,
		GRPCConfig: cfg.PocketGrpc,
	}

	// Building the client validates every configured app against the chain: the
	// address/key pairing, that the app exists, and which single service it is
	// staked for. There is no separate "check the apps" pass any more because a
	// client that built successfully has already done it.
	PocketClient, err := pocket.NewClient(
		nodeConfig,
		cfg.Apps,
		cfg.Services,
		relayCeiling(cfg),
		l,
	)
	if err != nil {
		l.Fatal().Err(err).Msg("Failed to create Pocket Network client")
	}

	// Start the block pollers that rotate the cached sessions. Without this the
	// client would keep relaying against a session the chain has already retired.
	if err := PocketClient.Start(context.Background()); err != nil {
		l.Fatal().Err(err).Msg("Failed to start Pocket Network client")
	}

	temporalClientOptions := client.Options{
		HostPort:  fmt.Sprintf("%s:%d", cfg.Temporal.Host, cfg.Temporal.Port),
		Namespace: cfg.Temporal.Namespace,
		Logger:    logger.NewZerologAdapter(*l),
	}
	ensureTemporalNamespaceExists(&temporalClientOptions, l)
	temporalClient, err := client.Dial(temporalClientOptions)
	if err != nil {
		l.Fatal().Err(err).Msg("unable to create ac Temporal Client")
	}
	l.Info().
		Str("Namespace", temporalClientOptions.Namespace).
		Str("TaskQueue", cfg.Temporal.TaskQueue).
		Msg("Successfully connected to Temporal Server")

	ac := &types.App{
		Logger:          l,
		Config:          cfg,
		PocketClient:    PocketClient,
		Mongodb:         m,
		ExternalMongoDb: externalMongoDb,
		LLMTokens:       llmTokenResolver,
		TemporalClient:  temporalClient,
		ExternalHttpClient: &http.Client{
			Timeout: time.Second * 6000,
		},
	}

	// set this to workflows and activities to avoid use of context.Context
	workflows.SetAppConfig(ac)
	activities.SetAppConfig(ac)

	// Seed and periodically refresh the external bindings cache.
	ac.SetExternalBindings(externalBindings)
	startExternalBindingsRefresh(externalMongoDb, ac, l)

	return ac
}

// relayCeiling resolves the HTTP-client ceiling for a single relay.
//
// Config is allowed to be silent about it — `relay` itself is optional — so it
// falls back rather than capping long relays at zero.
func relayCeiling(cfg *types.Config) time.Duration {
	maxRelayTimeout := types.DefaultMaxRelayTimeout
	if cfg.Relay != nil && cfg.Relay.MaxRelayTimeout > 0 {
		maxRelayTimeout = cfg.Relay.MaxRelayTimeout
	}
	return time.Duration(maxRelayTimeout) * time.Second
}

// InitLogger - initialize logger
func InitLogger(config *types.Config) *zerolog.Logger {
	lvl := zerolog.InfoLevel

	if config.LogLevel != "" {
		if l, err := zerolog.ParseLevel(config.LogLevel); err != nil {
			log.Fatal().Err(err).Msg("unable to parse log_level value")
		} else {
			lvl = l
		}
	}

	log.Logger.Level(lvl)

	ctx := zerolog.New(
		zerolog.ConsoleWriter{
			Out:        os.Stderr,
			TimeFormat: time.RFC3339,
		},
	).Level(lvl).With().Timestamp()

	if lvl >= zerolog.DebugLevel {
		ctx = ctx.Caller()
	}

	l := ctx.Str("App", RequesterAppName).Logger()

	zerolog.TimestampFieldName = "t"
	zerolog.MessageFieldName = "msg"
	zerolog.LevelFieldName = "lvl"

	return &l
}

// LoadConfigFile - read file from default path $HOME/requester/config.json
func LoadConfigFile() *types.Config {
	c := types.Config{}
	configPathEnv := os.Getenv("CONFIG_PATH")
	configPathDefault := filepath.Join(os.ExpandEnv("$HOME"), RequesterAppName, "config.json")
	if configPathEnv == "" {
		log.Warn().Str("Default", configPathDefault).Msg("Missing CONFIG_PATH. Using default")
		configPathEnv = configPathDefault
	}
	configFilePath, err := filepath.Abs(configPathEnv)

	if err != nil {
		log.Fatal().Str("Path", configFilePath).Msg("unable to resolve path")
	}

	if _, err := os.Stat(configFilePath); os.IsNotExist(err) {
		log.Fatal().Msg("no config file found...")
	}

	var jsonFile *os.File
	jsonFile, err = os.OpenFile(configFilePath, os.O_RDONLY, os.ModePerm)
	if err != nil {
		log.Fatal().Err(err).Str("Path", configFilePath).Msg("cannot open config json file")
	}

	defer func(jsonFile *os.File) {
		err := jsonFile.Close()
		if err != nil {
			log.Error().Err(err).Msg("error closing json file")
			return
		}
	}(jsonFile)

	b, err := io.ReadAll(jsonFile)
	if err != nil {
		log.Fatal().Err(err).Str("Path", configFilePath).Msg("cannot read config file")
	}
	// Stale config guard: the external suppliers used to be configured in the
	// file via "external_suppliers". That field is gone; a leftover entry must
	// fail startup loudly rather than be silently ignored.
	var rawConfig map[string]json.RawMessage
	if err := json.Unmarshal(b, &rawConfig); err != nil {
		log.Fatal().Err(err).Str("Path", configFilePath).Msg("cannot read config file into json")
	}
	if _, stale := rawConfig["external_suppliers"]; stale {
		log.Fatal().Str("Path", configFilePath).Msg("stale 'external_suppliers' key found in config; external models/providers are now managed in the database")
	}
	// Same guard for the provider keys database: keys now live in OpenBao and
	// are read by id (BAO_ADDR/BAO_ROLE), so a leftover URI is a stale config.
	if _, stale := rawConfig["keys_mongodb_uri"]; stale {
		log.Fatal().Str("Path", configFilePath).Msg("stale 'keys_mongodb_uri' key found in config; provider keys are now read from OpenBao (BAO_ADDR/BAO_ROLE)")
	}

	err = json.Unmarshal(b, &c)
	if err != nil {
		log.Fatal().Err(err).Str("Path", configFilePath).Msg("cannot read config file into json")
	}

	return &c
}

// loadExternalBindings returns active model/provider metadata joined by the
// model's active provider. Provider secrets are intentionally not loaded.
func loadExternalBindings(m mongodb.MongoDb, l *zerolog.Logger) (map[string]types.ExternalBinding, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	modelsCursor, err := m.GetCollection(types.ExternalModelsCollection).Find(ctx, bson.M{"active_provider": bson.M{"$ne": ""}})
	if err != nil {
		return nil, err
	}
	defer modelsCursor.Close(ctx)
	var models []types.ExternalModelDoc
	if err := modelsCursor.All(ctx, &models); err != nil {
		return nil, err
	}

	providerKeys := make([]string, 0, len(models))
	for _, model := range models {
		providerKeys = append(providerKeys, model.ActiveProvider)
	}

	bindings := make(map[string]types.ExternalBinding, len(models))
	if len(providerKeys) == 0 {
		return bindings, nil
	}

	providersCursor, err := m.GetCollection(types.ExternalProvidersCollection).Find(ctx, bson.M{"provider_key": bson.M{"$in": providerKeys}})
	if err != nil {
		return nil, err
	}
	defer providersCursor.Close(ctx)
	var providers []types.ExternalProviderDoc
	if err := providersCursor.All(ctx, &providers); err != nil {
		return nil, err
	}

	bindings = joinExternalBindings(models, providers)
	l.Info().Int("count", len(bindings)).Msg("loaded external bindings")
	return bindings, nil
}

// joinExternalBindings joins each model to its active provider. A model is
// left out when that provider is missing, inactive, has no auth_token_id, or
// does not list the model.
func joinExternalBindings(models []types.ExternalModelDoc, providers []types.ExternalProviderDoc) map[string]types.ExternalBinding {
	providersByKey := make(map[string]types.ExternalProviderDoc, len(providers))
	for _, provider := range providers {
		providersByKey[provider.ProviderKey] = provider
	}

	bindings := make(map[string]types.ExternalBinding, len(models))
	for _, model := range models {
		provider, ok := providersByKey[model.ActiveProvider]
		if !ok || !provider.Active || provider.AuthTokenId == "" {
			continue
		}
		providerModel, ok := model.Providers[model.ActiveProvider]
		if !ok {
			continue
		}
		supplierAddress := types.ExternalSupplierIdentifier + model.ModelKey
		bindings[supplierAddress] = types.ExternalBinding{
			SupplierAddress:   supplierAddress,
			ModelKey:          model.ModelKey,
			ProviderKey:       provider.ProviderKey,
			ModelName:         providerModel.ModelName,
			EndpointBaseURL:   provider.EndpointBaseURL,
			AuthType:          provider.AuthType,
			TimeBetweenRelays: model.TimeBetweenRelays,
			AuthTokenId:       provider.AuthTokenId,
		}
	}
	return bindings
}

// startExternalBindingsRefresh launches a background goroutine to periodically
// refresh the active external model/provider bindings cache.
func startExternalBindingsRefresh(externalMongoDb mongodb.MongoDb, ac *types.App, l *zerolog.Logger) {
	interval := types.DefaultExternalModelsRefreshInterval
	if ac.Config.ExternalModelsRefreshInterval > 0 {
		interval = ac.Config.ExternalModelsRefreshInterval
	}

	go func() {
		ticker := time.NewTicker(time.Duration(interval) * time.Second)
		defer ticker.Stop()
		l.Info().Int("interval_seconds", interval).Msg("starting external binding refresh ticker")

		for range ticker.C {
			bindings, err := loadExternalBindings(externalMongoDb, l)
			if err != nil {
				l.Error().Err(err).Msg("failed to refresh external bindings")
				continue
			}
			ac.SetExternalBindings(bindings)
		}
	}()
}
