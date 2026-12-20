"""Refresh the offline text price snapshot from a reviewed local models.dev/api.json.

Usage: python tools/model_prices.py api.json YYYY-MM-DD
Review DeepSeek peak/off-peak and provider pricing before committing the diff.
No network access or deployment credentials are used.
"""

import datetime
import json
import math
import sys
from pathlib import Path


def snapshot(api, as_of):
    providers = {}
    for name in ("anthropic", "deepseek", "openai", "moonshotai", "moonshotai-cn", "zhipuai"):
        rows = {}
        for model, entry in sorted(api[name]["models"].items()):
            cost = entry.get("cost", {})
            if (entry.get("id") != model or not entry.get("tool_call")
                    or entry.get("modalities", {}).get("output") != ["text"]
                    or not {"input", "output"} <= cost.keys()
                    or cost.get("reasoning", cost["output"]) != cost["output"]):
                continue
            rates = {k: cost[k] for k in ("input", "output", "cache_read", "cache_write") if k in cost}
            if any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in rates.values()):
                raise ValueError(f"Invalid price for {name}/{model}")
            rows[model] = rates
        if not rows:
            raise ValueError(f"Missing prices for {name}")
        providers[name] = rows
    return {"as_of": datetime.date.fromisoformat(as_of).isoformat(), "providers": providers}


if __name__ == "__main__":
    data = snapshot(json.loads(Path(sys.argv[1]).read_text("utf8")), sys.argv[2])
    output = Path(__file__).resolve().parents[1] / "server/internal/llm/catalog/prices.json"
    output.write_text(json.dumps(data, indent=2) + "\n", encoding="utf8", newline="\n")
