# Development Environment with TILT

To deploy the development environment you will need a local k8s cluster, we recommend [KIND](https://kind.sigs.k8s.io/).
Then you will need to install [TILT](https://docs.tilt.dev/), depending on you OS, this will vary.

To deploy just execute:

```bash
tilt up
```

then visit [127.0.0.1:10350](127.0.0.1:10350) and wait until all services are green.

To delete the deployment just execute:

```bash
tilt down
```

### External Services

To deploy the dev env you will need to have access to:
- A Pocket Node for RPC calls
- One (or more) Pocket Application private key (staked in the used services)

This data should be added to a `.env` file that must be at the same level of the `Tiltfile`, we provide a sample of that file, but you will need to change the values:
```dotenv
# POKT Network RPCs
POKT_RPC="http://127.0.0.1:26657"
POKT_GRPC="127.0.0.1:9090"
# Pockent Network Apps used for relaying
APPS_LIST={"app_address" : "app_pk_hex", "app_address" : "app_pk_hex"}
# Services to watch and the associated app addresses
APPS_PER_SERVICE="<service id>=<app address>, <service id>=<app address>"
# Per-service settings. `rpc_type` selects which of the transports the suppliers
# of that service advertise the relays are sent over (json_rpc | rest |
# comet_bft | grpc). Optional: a service that is not listed defaults to "rest".
POKT_SERVICES={"<service id>": {"rpc_type": "rest"}}
# Huggingface token, for dataset downloading
HF_TOKEN="YOUR TOKEN"
```

These values will be replaced in all `*.template.yaml`.

### External provider keys (OpenBao)

The requester reads the API keys of external providers from OpenBao, never
from MongoDB. Tilt runs a dev OpenBao (`dependencies/openbao/openbao-dev.yaml`:
in-memory, root token `dev-root`, port-forwarded on `8200`) with the same
`ml-testbench` role and read-only policy as production, and the requester logs
in with its `ml-testbench` ServiceAccount (`BAO_ADDR`/`BAO_ROLE` are set in
`apps/requester/base/deployment.yaml`).

Write the key with the dev root token under an id of your choice:

```bash
curl -X POST http://127.0.0.1:8200/v1/secret/data/llm-tokens/testbench/my-provider-key \
  -H "X-Vault-Token: dev-root" \
  -d '{"data": {"value": "sk-..."}}'
```

Then set `"auth_token_id": "my-provider-key"` on the provider in
`external_providers` (see `scripts/mongodb-loader`). The dev OpenBao keeps
everything in memory, so keys are lost when its pod restarts.

### Deploying a task

The default configuration of the development environment includes a task dependency on the `liveness_v0` taxonomy and the `identity` signature (for POKT suppliers). This means that before being able to test an arbitrary task under the `lmeh-generative` you will need to execute (successfully) the `liveness_v0` task and the `identity` signature check (or remove them from config).
So the green-path should be, first trigger the identity check:
```bash
python3 trigger_tasks.py --pokt-service-apps '{"text-to-text": ["pokt---APP-ADDRESS"]}' --identity
```
then trigger the liveness task like this:

```bash
python3 trigger_tasks.py --pokt-service-apps '{"text-to-text": ["pokt---APP-ADDRESS"]}' --generative --taxonomy ../taxonomies/liveness_v0-2.tax --framework-postfix liveness
```

This command will start the `identity` signature check and execute all the tasks included in the `liveness` taxonomy and include them under the framework `lmeh-liveness` (the only one that has no other dependency for execution). The `--generative` flag instructs the script to not create the `tokenizer` and `config` tasks of the `signatures` framework, because they are not needed for this kind of framework.

After this task is working, you can trigger any additional task, such as:
```bash
python3 trigger_tasks.py --pokt-service-apps '{"text-to-text": ["pokt1wvn4a8kj4mfnq0cjakadskxwr2zkev35psjxh9"]}' --generative --task babisteps-chat_zero_shot-task_04-listing
```
This command will create the schedule for task `babisteps-chat_zero_shot-task_04-listing` under the `lmeh-generative` framework which will only be executed if the `liveness_v0` taxonomy is working and the identity checks have finished.

Note: The summarizer, which creates the identity and taxonomy summaries needed by the manager to check for dependencies are set to be executed every 1 hour. So you will need to manually trigger the workflow `summary-lookup` if you want to have the summary created after you have the identity calculated and then again to have some test on the `liveness` taxonomy tasks.




### Troubleshot

It can happen that the deployment fails to start due to the `too many files open` error. To solve this execute:

```bash
sudo sysctl fs.inotify.max_user_watches=524288
sudo sysctl fs.inotify.max_user_instances=512
```
