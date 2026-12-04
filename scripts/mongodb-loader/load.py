#!/usr/bin/env python3
"""Load external models and providers into MongoDB."""

import argparse
import json
import sys
from pathlib import Path
from urllib.parse import urlparse

from pymongo import MongoClient


def load_json(path: Path) -> list[dict]:
    with open(path, "r") as f:
        return json.load(f)


def get_db_name(uri: str) -> str:
    parsed = urlparse(uri)
    return parsed.path.lstrip("/") or "test"


def upsert_models(collection, docs: list[dict]) -> int:
    count = 0
    for doc in docs:
        collection.update_one(
            {"model_key": doc["model_key"]},
            {"$set": doc},
            upsert=True,
        )
        count += 1
    return count


def upsert_providers(collection, docs: list[dict]) -> int:
    count = 0
    for doc in docs:
        if "key_id" in doc:
            raise ValueError(
                f"provider {doc.get('provider_key')!r} uses 'key_id'; provider keys "
                "now live in OpenBao, set 'auth_token_id' to the id the key is "
                "stored under (llm-tokens/testbench/<id>)"
            )
        collection.update_one(
            {"provider_key": doc["provider_key"]},
            {"$set": doc},
            upsert=True,
        )
        count += 1
    return count


def main():
    script_dir = Path(__file__).parent

    parser = argparse.ArgumentParser(
        description="Load external models/providers into MongoDB"
    )
    parser.add_argument(
        "--external-uri",
        required=True,
        help="MongoDB URI for external_models + external_providers DB",
    )
    parser.add_argument(
        "--models",
        type=Path,
        default=script_dir / "external_models_sample.json",
        help="Path to models JSON file",
    )
    parser.add_argument(
        "--providers",
        type=Path,
        default=script_dir / "external_providers_sample.json",
        help="Path to providers JSON file",
    )

    args = parser.parse_args()

    for label, path in [
        ("models", args.models),
        ("providers", args.providers),
    ]:
        if not path.exists():
            print(f"ERROR: {label} file not found: {path}", file=sys.stderr)
            sys.exit(1)

    models_data = load_json(args.models)
    providers_data = load_json(args.providers)

    print(
        f"Loaded {len(models_data)} models, {len(providers_data)} providers from files"
    )

    external_client = MongoClient(args.external_uri, serverSelectionTimeoutMS=10000)
    external_db_name = get_db_name(args.external_uri)
    external_db = external_client[external_db_name]

    print(f"Connecting to external DB '{external_db_name}'...")
    external_client.admin.command("ping")

    n_models = upsert_models(external_db["external_models"], models_data)
    print(f"  Upserted {n_models} documents into external_models")

    n_providers = upsert_providers(external_db["external_providers"], providers_data)
    print(f"  Upserted {n_providers} documents into external_providers")

    external_client.close()

    print("Done.")


if __name__ == "__main__":
    main()
