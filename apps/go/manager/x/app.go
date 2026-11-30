package x

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"manager/activities"
	"manager/types"
	"manager/workflows"
	"os"
	"packages/logger"
	"packages/mongodb"
	"packages/pocket"
	"path/filepath"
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
)

// Set application name
var ManagerAppName = "manager"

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
		types.SuppliersCollection,
		types.ResultsCollection,
		types.PromptsCollection,
		types.ResponsesCollection,
		types.NumericalTaskCollection,
		types.SignaturesTaskCollection,
		types.TaxonomySummariesCollection,
		types.TackedTaskSamplesCollection,
	}, l)

	// Separate client for the external models/providers database (a different
	// database from the main app DB).
	if cfg.ExternalMongodbUri == "" {
		l.Fatal().Msg("external_mongodb_uri is required to load external models/providers")
	}
	externalMongoDb := mongodb.NewClient(cfg.ExternalMongodbUri, []string{
		types.ExternalModelsCollection,
	}, l)

	// Cache the active external models at startup so the SupplierManager can
	// build the external supplier list from the database instead of config.
	externalModels, err := loadActiveExternalModels(externalMongoDb, l)
	if err != nil {
		l.Fatal().Err(err).Msg("failed to load active external models")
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
		pocket.DefaultSenderTimeout,
		l,
	)
	if err != nil {
		l.Fatal().Err(err).Msg("Failed to create Pocket Network client")
	}

	// Start the block pollers that rotate the cached sessions. The manager only
	// reads sessions, but a stale one would report the suppliers of a session
	// the chain has already retired.
	if err := PocketClient.Start(context.Background()); err != nil {
		l.Fatal().Err(err).Msg("Failed to start Pocket Network client")
	}

	// Create a temporal client for triggering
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

		// Create instance of App data
	ac := &types.App{
		Logger:          l,
		Config:          cfg,
		PocketClient:    PocketClient,
		Mongodb:         m,
		ExternalMongoDb: externalMongoDb,
		TemporalClient:  temporalClient,
	}

	// set this to workflows and activities to avoid use of context.Context
	workflows.SetAppConfig(ac)
	activities.SetAppConfig(ac)

	// Seed and periodically refresh the active external models cache.
	ac.SetExternalModels(externalModels)
	startExternalModelsRefresh(externalMongoDb, ac, l)

	return ac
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

	l := ctx.Str("App", ManagerAppName).Logger()

	zerolog.TimestampFieldName = "t"
	zerolog.MessageFieldName = "msg"
	zerolog.LevelFieldName = "lvl"

	return &l
}

// LoadConfigFile - read file from default path $HOME/..ManagerAppName../config.json
func LoadConfigFile() *types.Config {
	c := types.Config{}
	configPathEnv := os.Getenv("CONFIG_PATH")
	configPathDefault := filepath.Join(os.ExpandEnv("$HOME"), ManagerAppName, "config.json")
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

	err = json.Unmarshal(b, &c)
	if err != nil {
		log.Fatal().Err(err).Str("Path", configFilePath).Msg("cannot read config file into json")
	}

	return &c
}

// loadActiveExternalModels returns every document in external_models that has a
// non-empty active_provider, i.e. the models the manager currently wants
// relayed.
func loadActiveExternalModels(m mongodb.MongoDb, l *zerolog.Logger) ([]types.ExternalModelDoc, error) {
	coll := m.GetCollection(types.ExternalModelsCollection)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cursor, err := coll.Find(ctx, bson.M{"active_provider": bson.M{"$ne": ""}})
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	var docs []types.ExternalModelDoc
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}
	l.Info().Int("count", len(docs)).Msg("loaded active external models")
	return docs, nil
}

// startExternalModelsRefresh launches a background goroutine to periodically
// refresh the active external models cache from the database.
func startExternalModelsRefresh(externalMongoDb mongodb.MongoDb, ac *types.App, l *zerolog.Logger) {
	interval := types.DefaultExternalModelsRefreshInterval
	if ac.Config.ExternalModelsRefreshInterval > 0 {
		interval = ac.Config.ExternalModelsRefreshInterval
	}

	go func() {
		ticker := time.NewTicker(time.Duration(interval) * time.Second)
		defer ticker.Stop()
		l.Info().Int("interval_seconds", interval).Msg("starting external model refresh ticker")

		for range ticker.C {
			models, err := loadActiveExternalModels(externalMongoDb, l)
			if err != nil {
				l.Error().Err(err).Msg("failed to refresh external models")
				continue
			}
			ac.SetExternalModels(models)
			l.Info().Int("count", len(models)).Msg("refreshed active external models")
		}
	}()
}
