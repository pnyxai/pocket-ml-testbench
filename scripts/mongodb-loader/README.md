# mongodb-loader

Provisions the testbench's external-supplier data into MongoDB.

It reads three JSON files — one per collection — and upserts them into the
appropriate databases:

| File (sample)                      | Collection          | Database (URI)            |
|------------------------------------|---------------------|---------------------------|
| `external_models_sample.json`      | `external_models`   | external (`--external-uri`)|
| `external_providers_sample.json`   | `external_providers`| external (`--external-uri`)|
| `provider_keys_sample.json`        | `provider_keys`     | keys (`--keys-uri`)       |

`external_models` and `external_providers` live in the **external** database;
`provider_keys` lives in a **separate** keys database (see the Go apps' config:
`external_mongodb_uri` and `keys_mongodb_uri`).

Upserts are keyed by `model_key`, `provider_key`, and `_id` respectively, so the
script is safe to re-run.

## Prerequisites

This folder is its own `uv` project. From this directory (`scripts/`):

```bash
uv sync
```

## Usage

```bash
uv run mongodb-loader/load.py \
  --external-uri "mongodb://user:pass@host:27017/pocket-ml-external?replicaSet=devRs" \
  --keys-uri      "mongodb://user:pass@host:27017/pocket-ml-keys?replicaSet=devRs"
```

By default the `*_sample.json` files next to the script are loaded. Override
with the `--models`, `--providers`, and `--keys` flags (paths to your own JSON
files; only `*_sample.json` files are committed — see `.gitignore`).

```bash
uv run mongodb-loader/load.py \
  --external-uri "$EXTERNAL_MONGODB_URI" \
  --keys-uri      "$KEYS_MONGODB_URI" \
  --models   /path/to/my_models.json \
  --providers /path/to/my_providers.json \
  --keys     /path/to/my_keys.json
```

## Data format

`provider_keys` entries use a string `_id` (24-char hex) and `external_providers`
use a string `key_id` (24-char hex) referencing a `provider_keys._id`; both are
converted to MongoDB `ObjectId` on load:

```json
// provider_keys
[{ "_id": "60c29f1a5b5b2c00f1b2d3e4", "key": "sk-..." }]

// external_providers
[{ "provider_key": "some_provider", "key_id": "60c29f1a5b5b2c00f1b2d3e4", ... }]
```
