#!/usr/bin/env python3
"""Load external models, providers, and keys into MongoDB."""

import argparse
import json
import sys
from pathlib import Path
from urllib.parse import urlparse

from pymongo import MongoClient
from bson import ObjectId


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
        key_id = doc.get("key_id")
        if key_id and isinstance(key_id, str):
            doc["key_id"] = ObjectId(key_id)
        elif key_id is None:
            doc["key_id"] = None
        collection.update_one(
            {"provider_key": doc["provider_key"]},
            {"$set": doc},
            upsert=True,
        )
        count += 1
    return count


def upsert_keys(collection, docs: list[dict]) -> int:
    count = 0
    for doc in docs:
        if "_id" not in doc:
            raise ValueError("provider_keys entry is missing '_id'")
        doc = dict(doc)
        if isinstance(doc["_id"], str):
            doc["_id"] = ObjectId(doc["_id"])
        # _id is immutable, so it goes in the filter (and is used on insert)
        # but must be removed from the $set payload.
        key_id = doc.pop("_id")
        collection.update_one(
            {"_id": key_id},
            {"$set": doc},
            upsert=True,
        )
        count += 1
    return count


def main():
    script_dir = Path(__file__).parent

    parser = argparse.ArgumentParser(
        description="Load external models/providers/keys into MongoDB"
    )
    parser.add_argument(
        "--external-uri",
        required=True,
        help="MongoDB URI for external_models + external_providers DB",
    )
    parser.add_argument(
        "--keys-uri",
        required=True,
        help="MongoDB URI for the provider_keys DB",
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
    parser.add_argument(
        "--keys",
        type=Path,
        default=script_dir / "provider_keys_sample.json",
        help="Path to provider keys JSON file",
    )

    args = parser.parse_args()

    for label, path in [
        ("models", args.models),
        ("providers", args.providers),
        ("keys", args.keys),
    ]:
        if not path.exists():
            print(f"ERROR: {label} file not found: {path}", file=sys.stderr)
            sys.exit(1)

    models_data = load_json(args.models)
    providers_data = load_json(args.providers)
    keys_data = load_json(args.keys)

    print(
        f"Loaded {len(models_data)} models, {len(providers_data)} providers, {len(keys_data)} keys from files"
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

    keys_client = MongoClient(args.keys_uri, serverSelectionTimeoutMS=10000)
    keys_db_name = get_db_name(args.keys_uri)
    keys_db = keys_client[keys_db_name]

    print(f"Connecting to keys DB '{keys_db_name}'...")
    keys_client.admin.command("ping")

    n_keys = upsert_keys(keys_db["provider_keys"], keys_data)
    print(f"  Upserted {n_keys} documents into provider_keys")

    external_client.close()
    keys_client.close()

    print("Done.")


if __name__ == "__main__":
    main()
