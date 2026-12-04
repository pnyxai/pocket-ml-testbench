# mongodb-loader

Provisions the testbench's external-supplier data into MongoDB.

It reads two JSON files — one per collection — and upserts them into the
external database:

| File (sample)                      | Collection          | Database (URI)             |
|------------------------------------|---------------------|----------------------------|
| `external_models_sample.json`      | `external_models`   | external (`--external-uri`)|
| `external_providers_sample.json`   | `external_providers`| external (`--external-uri`)|

Upserts are keyed by `model_key` and `provider_key` respectively, so the
script is safe to re-run.

Provider keys are **not** loaded by this script and are never stored in
MongoDB. They live in OpenBao (see [Provider keys](#provider-keys)).

## Prerequisites

This folder is its own `uv` project. From this directory (`scripts/`):

```bash
uv sync
```

## Usage

```bash
uv run mongodb-loader/load.py \
  --external-uri "mongodb://user:pass@host:27017/pocket-ml-external?replicaSet=devRs"
```

By default the `*_sample.json` files next to the script are loaded. Override
with the `--models` and `--providers` flags (paths to your own JSON
files; only `*_sample.json` files are committed — see `.gitignore`).

```bash
uv run mongodb-loader/load.py \
  --external-uri "$EXTERNAL_MONGODB_URI" \
  --models   /path/to/my_models.json \
  --providers /path/to/my_providers.json
```

## Provider keys

Each `external_providers` entry names its provider key by `auth_token_id`, a
string id. The key itself is stored in OpenBao at
`secret/data/llm-tokens/testbench/<id>` (field `value`), for example:

```bash
bao kv put secret/llm-tokens/testbench/<id> value=sk-...
```

Put the returned id in the provider entry:

```json
// external_providers
[{ "provider_key": "some_provider", "auth_type": "bearer", "auth_token_id": "3f1c2a9e-7b4d-4c1a-9e2f-5a6b7c8d9e0f", ... }]
```

The requester reads the key from OpenBao with its own read-only role
(`ml-testbench`). A provider without `auth_token_id` is skipped. To rotate a
key, store a new one under a new id, update `auth_token_id`, and delete the old
one from OpenBao. An entry that still uses the old `key_id` field is rejected by
the loader.
