# The Requester App (Morse - V0)

The `Requester` App will process any task that is in the `tasks` collection and has field `done=false`. 
It will pick the task, recontruct the prompt, path and target supplier address and if the supplier is within a session it will send the relay.
After the relay is done it will withe the raw response to the `responses` collection. 

The Requester app will handle all expected situations with a permissionless supplier:
- No answer.
- Refuse to work (due to proof sealed or out of session).
- Respond correctly with a 4xx answer.
The Requester will only retry the relay when it is correct to do so.

## External provider keys (OpenBao)

Relays to external suppliers authenticate with a provider key that is never
stored in MongoDB. Each `external_providers` document names its key by
`auth_token_id`, the id under which the key is stored in OpenBao. The key itself lives in
OpenBao (KV v2) at `secret/data/llm-tokens/testbench/<auth_token_id>`, field
`value`, and the requester reads it at relay time.

The worker requires two environment variables and refuses to start without
them:

| Variable    | Example                               |
|-------------|---------------------------------------|
| `BAO_ADDR`  | `http://openbao:8200`                 |
| `BAO_ROLE`  | `ml-testbench`                        |

It logs in with Kubernetes auth as `BAO_ROLE` (the pod's ServiceAccount must be
bound to that role, whose policy only reads `secret/data/llm-tokens/testbench/*`),
caches each key for 60 s, and never logs a key. A provider without
`auth_token_id` is skipped. A revoked key fails the relay without retries; an
unreachable OpenBao fails it with retries. The old `keys_mongodb_uri` config
key is rejected at startup.
