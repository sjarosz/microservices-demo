"""Build-time edits to NLWeb's stock config for the shop: OpenAI-compatible LLM and embeddings (reached through
llmmeter), one Qdrant server as the only store, production mode. Everything else stays as upstream ships it."""
import sys
from pathlib import Path

import yaml

cfg = Path(sys.argv[1])


def edit(name, change):
    path = cfg / name
    data = yaml.safe_load(path.read_text())
    change(data)
    path.write_text(yaml.safe_dump(data, sort_keys=False))


def llm(d):
    d["preferred_endpoint"] = "openai"


def embedding(d):
    d["preferred_provider"] = "openai"


def retrieval(d):
    d["write_endpoint"] = "qdrant_url"
    for name, endpoint in d["endpoints"].items():
        endpoint["enabled"] = name == "qdrant_url"


def webserver(d):
    d["mode"] = "production"      # query parameters may not override the config


edit("config_llm.yaml", llm)
edit("config_embedding.yaml", embedding)
edit("config_retrieval.yaml", retrieval)
edit("config_webserver.yaml", webserver)
