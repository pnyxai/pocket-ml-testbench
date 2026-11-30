package workflows

import (
	"context"
	"fmt"
	"math/rand"
	"packages/logger"
	"requester/activities"
	"requester/types"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"packages/pocket"
)

type RequesterParams struct {
	App     string `json:"app"`
	Service string `json:"service"`
}

type RequesterResults struct {
	App                string         `json:"app"`
	Service            string         `json:"service"`
	TriggersBySupplier map[string]int `json:"triggers_by_suppliers"`
	SkippedBySupplier  map[string]int `json:"skips_by_suppliers"`
	Height             int64          `json:"height"`
	SessionHeight      int64          `json:"session_height"`
	TriggeredWorkflows []string       `json:"workflows"`
	// somehow, maybe we could identify when workflow trigger fail because it is already waiting
	SkippedWorkflows []string `json:"skipped_workflows"`
}

var RequesterName = "Requester"

// Requester check sessions
func (wCtx *Ctx) Requester(ctx workflow.Context, params RequesterParams) (r *RequesterResults, e error) {
	l := logger.GetWorkflowLogger(RequesterName, ctx, params)
	defer func() {
		if e != nil {
			l.Error("Workflow ends with error", "error", e, params.App, "Service", params.Service)
		} else {
			l.Debug("Requester workflow ends successfully", params.App, "Service", params.Service)
		}
	}()

	ao := workflow.ActivityOptions{
		TaskQueue:           wCtx.App.Config.Temporal.TaskQueue,
		StartToCloseTimeout: 300 * time.Second,
		WaitForCancellation: true,
		RetryPolicy: &temporal.RetryPolicy{
			BackoffCoefficient: 1,
			MaximumAttempts:    1,
		},
	}

	l.Info("Starting workflow", "Application", params.App, "Service", params.Service)

	// get_block_params
	getHeightActivityCtx := workflow.WithActivityOptions(ctx, ao)
	blockData := activities.GetHeightResults{Height: -1}
	l.Debug("Calling GetHeight activity")
	getBlockErr := workflow.ExecuteActivity(
		getHeightActivityCtx,
		activities.Activities.GetHeight,
	).Get(getHeightActivityCtx, &blockData)
	if getBlockErr != nil {
		e = temporal.NewApplicationErrorWithCause("unable to get height", "GetHeight", getBlockErr)
		l.Error("GetHeight activity ends with error", "error", e)
		return nil, e
	}
	currHeight := blockData.Height
	l.Debug("Calling GetHeight activity ends")

	// Get request data depending if this is a POKT service or an external call
	var blocksPerSession int64
	var sessionHeight int64
	var sessionEndHeight int64
	var suppliers map[string]pocket.Endpoint
	suppliersTimeBetweenRelays := make(map[string]float64)
	if params.Service != types.ExternalServiceName {

		// get app
		appFound := false
		getAppActivityCtx := workflow.WithActivityOptions(ctx, ao)
		l.Debug("Calling GetApp activity")
		getAppErr := workflow.ExecuteActivity(
			getAppActivityCtx,
			activities.Activities.GetApp,
			activities.GetAppParams{
				Address: params.App,
				Service: params.Service,
			},
		).Get(getAppActivityCtx, &appFound)
		if getAppErr != nil {
			e = temporal.NewApplicationErrorWithCause("unable to get app", "GetApp", getBlockErr)
			l.Error("GetApp activity ends with error", "error", e)
			return nil, e
		}
		l.Debug("Calling GetApp activity ends")
		if !appFound {
			e = temporal.NewNonRetryableApplicationError("application not found in available Apps list", "ApplicationNotFound", nil)
			return nil, e
		}

		// get session
		getSessionActivityCtx := workflow.WithActivityOptions(ctx, ao)
		appSession := pocket.SessionInfo{}
		l.Debug("Calling GetSession activity")
		getSessionErr := workflow.ExecuteActivity(
			getSessionActivityCtx,
			activities.Activities.GetSession,
			activities.GetSessionParams{
				Address: params.App,
				Service: params.Service,
			},
		).Get(getSessionActivityCtx, &appSession)
		if getSessionErr != nil {
			e = temporal.NewNonRetryableApplicationError("Could not get session data", "SessionNotFound", getSessionErr)
			l.Error(fmt.Sprintf("Error getting session data for app %s in service %s", params.App, params.Service))
			return nil, e
		}
		l.Debug("Calling GetSession activity ends")

		// get_block_params
		//
		// The session boundaries come from the signed session header, not from
		// arithmetic. `NumBlocksPerSession * SessionNumber` used to stand in for
		// the session height here, but poktroll numbers sessions on an anchored
		// grid, so once num_blocks_per_session has been changed the session
		// number is a monotonic counter and that product is not a block height.
		blocksPerSession = appSession.NumBlocksPerSession
		sessionHeight = appSession.SessionStartHeight
		sessionEndHeight = appSession.SessionEndHeight

		// Get all the endpoints available in this session. This is a pure
		// reshape of what the activity already returned — no call of its own —
		// and the endpoints are already filtered to the transport configured for
		// this service, so a supplier that advertises other RPC types but not
		// this one is absent here and will not be assigned any prompts.
		suppliers = appSession.EndpointsBySupplier()

		// Add default time between relays to all of them
		for key := range suppliers {
			suppliersTimeBetweenRelays[key] = wCtx.App.Config.Relay.TimeBetweenRelays
		}

	} else {
		// This is a workflow for external services. The active models are read
		// from the cached external_models collection (populated at startup),
		// identified by "external_<model_key>". The endpoint/key are resolved
		// later, inside the Relayer activity, from the provider collections.
		suppliers = make(map[string]pocket.Endpoint)
		for _, model := range wCtx.App.GetExternalModels() {
			if model.ActiveProvider == "" {
				// Skip models that are not currently backed by an active provider.
				continue
			}
			thisAddr := types.ExternalSupplierIdentifier + model.ModelKey
			suppliers[thisAddr] = pocket.Endpoint{
				// This supplier name
				Supplier: thisAddr,
				// The endpoint is resolved in the Relayer activity; this is a
				// placeholder so the map shape stays consistent.
				Url: "",
			}
			// Set time between relays
			if model.TimeBetweenRelays > 0 {
				suppliersTimeBetweenRelays[thisAddr] = model.TimeBetweenRelays
			} else {
				suppliersTimeBetweenRelays[thisAddr] = wCtx.App.Config.Relay.TimeBetweenRelays
			}
		}

		// This is a placeholder to go through the task search. External
		// suppliers have no session, and the relayer never runs the session
		// tolerance check for them, so these two only have to be ordered.
		sessionHeight = 10
		sessionEndHeight = 10
		// External services have no session of their own, but the relayer still
		// does session arithmetic with this, so use the chain's real value as
		// reported by the GetHeight activity above.
		blocksPerSession = blockData.BlocksPerSession
	}

	// Select the workflow policy:
	// - enums.WORKFLOW_ID_REUSE_POLICY_TERMINATE_IF_RUNNING : This will discard any running relayer and
	// 			recreate the relayer task, this ensures that we get fresh tasks when the session changes
	// 			and avoids bad-requests due to old sessions. The flip side is that we can get lots of
	// 			"terminated" relayer tasks in the logs and we can also break the delay, since the delay is
	// 			calculated each time this function is executed.
	// - enums.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE : This will only re-execute the the relayer if the
	// 			task is already terminated, whether due to error or success. Requests that are queued or
	// 			running will not be affected. This is useful when the session does not matter (external
	// 			services) but can lead to bad requests for Pocket requests.
	// - enums.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY:  Allow starting a workflow execution
	// 			using the same workflow id, only when the last execution's final state is one of
	// 			[terminated, cancelled, timed out, failed].
	//			If we allow reuse on success prompts for external services, we might get edge cases were prompts
	// 			are triggered twice, because they are not already marked as "done" when the workflow started but are
	// 			executed by the relayer before the loop schedules them.

	// Best for POKT, given that when we pool MongoDB we explicitly search for prompts who's `trigger_session` is lower
	// than the current session, meaning, all new and all invalid sessions.
	use_policy := enums.WORKFLOW_ID_REUSE_POLICY_TERMINATE_IF_RUNNING
	if params.Service == types.ExternalServiceName {
		// Best for external, as we don't observe sessions here and we don't want to modify the delays without a reason.
		use_policy = enums.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY
	}

	// For these suppliers, get the pending tasks
	l.Debug("Calling GetTasks activity")
	request := activities.GetTasksParams{
		Suppliers:      make([]string, len(suppliers)),
		Service:        params.Service,
		CurrentSession: sessionHeight,
	}
	i := 0
	for supplierAddrres, _ := range suppliers {
		request.Suppliers[i] = supplierAddrres
		i += 1
	}
	getTasksActivityCtx := workflow.WithActivityOptions(ctx, ao)
	ltr := activities.GetTaskRequestResults{}
	getTasksErr := workflow.ExecuteActivity(
		getTasksActivityCtx,
		activities.Activities.GetTasks,
		request,
	).Get(getTasksActivityCtx, &ltr)
	if getTasksErr != nil {
		e = temporal.NewApplicationErrorWithCause("unable to get tasks", "GetTasks", getTasksErr)
		l.Error("GetTasks activity ends with error", "error", e)
		return
	}

	l.Debug("GetTasks activity ends", "tasks_found", len(ltr.TaskRequests))

	// With all the data, we will proceed to trigger the relaying workflow
	triggeredSupplierAddresses := make(map[string]int, 0)
	skippedSupplierAddresses := make(map[string]int, 0)
	skippedWorkflows := make([]string, 0)
	triggeredWorkflows := make([]string, 0)

	// Now we must divide tasks into groups of tasks with the same ADDRESS
	reqMap := activities.SplitByUniqueAddress(ltr.TaskRequests)

	// TODO : This takes too long, we need to improve the behavior, maybe batching requests per supplier? or scheduling
	// things per supplier? filtering existing prompt requests using other method than try and fail?
	// For each Supplier:
	for thisSupplier, theseSupplierReq := range reqMap {
		l.Debug("Processing group.", "supplier", thisSupplier, "number of elements", len(theseSupplierReq))
		// add only those suppliers that get pending tasks
		triggeredSupplierAddresses[thisSupplier] = 0
		// For each prompt request assigned to this supplier
		for reqIdx, tr := range theseSupplierReq {
			// Create a random timeout with a fixed time that marks the rate: 0+1 sec; 2 +- 1 sec ; 4 +- 1 sec ; etc...
			randomDelay := (rand.Float64() * wCtx.App.Config.Relay.TimeDispersion) +
				(float64(reqIdx) * suppliersTimeBetweenRelays[thisSupplier])
			// Create target endpoint, which already contains the session
			targetEndpoint := suppliers[tr.Supplier]
			// You can access desired attributes here.
			relayerRequest := activities.RelayerParams{
				AppAddress:        params.App,
				SupplierAddress:   tr.Supplier,
				TargetEndpoint:    targetEndpoint,
				Service:           request.Service,
				SessionHeight:     sessionHeight,
				SessionEndHeight:  sessionEndHeight,
				BlocksPerSession:  blocksPerSession,
				PromptId:          tr.PromptId,
				RelayTimeout:      tr.RelayTimeout,
				RelayTriggerDelay: randomDelay,
			}

			//  Here we start the workflow that will ultimately dispatch the relays to the supplier
			workflowOptions := client.StartWorkflowOptions{
				// with this format: "service-supplier-app-promptId"
				// we are sure that when its workflow runs again inside the same session and the task is still not done,
				// we will not get the same relayer workflow executed twice
				ID: fmt.Sprintf(
					"%s-%s-%s-%s",
					request.Service, tr.Supplier, params.App,
					tr.PromptId,
				),
				TaskQueue:                                wCtx.App.Config.Temporal.TaskQueue,
				WorkflowExecutionErrorWhenAlreadyStarted: true,
				WorkflowIDReusePolicy:                    use_policy,
				WorkflowTaskTimeout:                      (time.Duration(tr.RelayTimeout) * time.Second) + time.Duration(randomDelay*1000)*time.Millisecond + (time.Duration(30) * time.Second),
				RetryPolicy: &temporal.RetryPolicy{
					MaximumAttempts: 3,
				},
			}

			// Do not wait for a result by not Calling .Get() on the returned future
			wf, err := wCtx.App.TemporalClient.ExecuteWorkflow(
				context.Background(),
				workflowOptions,
				wCtx.Relayer,
				relayerRequest,
			)

			if err != nil {
				// check if error is because workflow is already in queue/failed
				// OTHERWISE fail the workflow
				if wf != nil {
					skippedWorkflows = append(skippedWorkflows, fmt.Sprintf("ID:%s/RUN_ID:%s", wf.GetID(), wf.GetRunID()))
					skippedSupplierAddresses[tr.Supplier] += 1
				}
				continue
			}

			// Track triggered
			triggeredSupplierAddresses[tr.Supplier] += 1
			triggeredWorkflows = append(triggeredWorkflows, fmt.Sprintf("ID:%s/RUN_ID:%s", wf.GetID(), wf.GetRunID()))

			// Update the prompt entry:
			// 		This is needed to keep triggers in sync, it must be done right now if the prompt is triggered
			if params.Service == types.ExternalServiceName {
				// patch session height since it will never change in external services
				// This will make all external services to be re-triggered every time we
				// execute this workflow, but the special re-use policy will prevent terminations.
				sessionHeight = 9
			}
			l.Debug("Calling SetPromptTriggerSession activity")
			triggerUpdate := activities.SetPromptTriggerSessionParams{
				PromptId:       tr.PromptId,
				TriggerSession: sessionHeight,
			}
			setPromptTriggerSessionActivityCtx := workflow.WithActivityOptions(ctx, ao)
			var errorSet error
			getTasksErr := workflow.ExecuteActivity(
				setPromptTriggerSessionActivityCtx,
				activities.Activities.SetPromptTriggerSession,
				triggerUpdate,
			).Get(setPromptTriggerSessionActivityCtx, &errorSet)
			if getTasksErr != nil {
				l.Error("SetPromptTriggerSession activity ends with error", "error", getTasksErr)
			}
			if errorSet != nil {
				l.Error("SetPromptTriggerSession mongo update ends with error", "error", errorSet)
			}

		}

	}

	result := RequesterResults{
		App:                params.App,
		Service:            params.Service,
		TriggersBySupplier: triggeredSupplierAddresses,
		SkippedBySupplier:  skippedSupplierAddresses,
		// check if this is the height of the block when the session is get or what
		Height:             currHeight,
		SessionHeight:      sessionHeight,
		TriggeredWorkflows: triggeredWorkflows,
		SkippedWorkflows:   skippedWorkflows,
	}

	return &result, nil
}
