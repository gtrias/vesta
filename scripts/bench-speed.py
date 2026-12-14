#!/usr/bin/env python3
"""Speed of one model through a Host's endpoint: decode, ttft, prefill and four answers at once.

    scripts/bench-speed.py MODEL [--endpoint URL] [--key-file FILE] [--runs N]

MODEL is an alias or a recipe the endpoint serves and that is already running: the script never loads a model
(`vesta up MODEL` first), so the load time is not in the numbers. The key is a Client's (`vesta clients add bench
--harness other`, then the file `vesta` prints). Prints one row per run:

    decode   tokens/s of one streamed ~1K-token prose answer, thinking off, timed from the first token
    ttft     seconds to that answer's first token (short prompt)
    prefill  prompt tokens/s reading a fresh ~16K-token prompt (max_tokens 1, random words: no prefix cache can help)
    agg4     total tokens/s with four such answers in flight (a one-slot engine serves them in turn)

The method is p4u's bench-speed.sh (https://github.com/p4u/rtx5090-vllm, MIT, rtx5090-vllm@726db0f), so numbers are
comparable with his table. Only the endpoint and the key are ours.
"""
import argparse
import concurrent.futures as cf
import json
import os
import random
import sys
import time
import urllib.error
import urllib.request

NOTHINK = {"enable_thinking": False}
TOPICS = ["the history of the bicycle", "how volcanoes form", "the life of honeybees", "the printing press"]
WORDS = "river stone cloud lamp garden window paper silver orange forest table bridge".split()


def stream(url, key, model, prompt, max_tokens):
    """One streamed chat completion: (start, first token, end, completion tokens, prompt tokens)."""
    body = {"model": model, "messages": [{"role": "user", "content": prompt}], "max_tokens": max_tokens,
            "temperature": 0.7, "stream": True, "stream_options": {"include_usage": True},
            "chat_template_kwargs": NOTHINK}
    req = urllib.request.Request(url + "/chat/completions", json.dumps(body).encode(),
                                 {"Content-Type": "application/json", "Authorization": "Bearer " + key})
    t0 = time.time()
    first = None
    chunks = 0
    usage = None
    with urllib.request.urlopen(req, timeout=1800) as r:
        for raw in r:
            line = raw.decode("utf-8", "replace").strip()
            if not line.startswith("data:") or line == "data: [DONE]":
                continue
            d = json.loads(line[5:])
            if d.get("usage"):
                usage = d["usage"]
            for c in d.get("choices", []):
                delta = c.get("delta", {})
                if delta.get("content") or delta.get("reasoning_content") or delta.get("reasoning"):
                    chunks += 1
                    if first is None:
                        first = time.time()
    end = time.time()
    n = (usage or {}).get("completion_tokens") or chunks
    return t0, first or end, end, n, (usage or {}).get("prompt_tokens")


def measure(url, key, model):
    def answer(i):
        return stream(url, key, model, f"Write about 700 words on {TOPICS[i % 4]}.", 1024)

    stream(url, key, model, "Say hi.", 8)  # warm-up
    t0, first, end, n, _ = answer(0)
    decode = (n - 1) / max(end - first, 1e-6)
    ttft = first - t0

    random.seed(time.time())
    prompt = " ".join(random.choice(WORDS) for _ in range(12500)) + "\nSay ok."
    t0, first, end, n, ptok = stream(url, key, model, prompt, 1)
    prefill = (ptok or 16000) / max(first - t0, 1e-6)

    t0 = time.time()
    with cf.ThreadPoolExecutor(4) as ex:
        res = list(ex.map(answer, range(4)))
    agg4 = sum(r[3] for r in res) / (time.time() - t0)
    return decode, ttft, prefill, agg4


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("model", help="alias or recipe, already running")
    ap.add_argument("--endpoint", default="http://127.0.0.1:7700/v1", help="the Host's /v1 URL (default %(default)s)")
    ap.add_argument("--key-file", default="~/.config/vesta/keys/bench.key",
                    help="file holding a Client's key (default %(default)s)")
    ap.add_argument("--runs", type=int, default=2, help="measurements in a row (default %(default)s)")
    a = ap.parse_args()
    try:
        key = open(os.path.expanduser(a.key_file)).read().strip()
    except OSError as e:
        sys.exit(f"bench-speed: {e}")
    print(f"{'run':>3} {'decode t/s':>10} {'ttft s':>7} {'prefill16k t/s':>15} {'agg4 t/s':>9}")
    for i in range(1, a.runs + 1):
        try:
            d, t, p, g = measure(a.endpoint.rstrip("/"), key, a.model)
        except urllib.error.HTTPError as e:
            sys.exit(f"bench-speed: HTTP {e.code}: {e.read().decode('utf-8', 'replace').strip()[:300]}")
        except urllib.error.URLError as e:
            sys.exit(f"bench-speed: {a.endpoint}: {e.reason}")
        print(f"{i:>3} {d:>10.0f} {t:>7.2f} {p:>15.0f} {g:>9.0f}", flush=True)


if __name__ == "__main__":
    main()
