"""Engine for danibor/oculus-v2.0-multilingual, an AI-text classifier (DeBERTa-v3-large, mean pooling, one logit).

No inference server loads its custom head (DesklibAIDetectionModel), so this one does. It speaks the two routes Vesta
needs:

  GET  /v1/models    503 until the weights are loaded, then the served model id (Vesta's readiness probe).
  POST /v1/classify  {"model": ..., "input": str | [str]} ->
                     {"object": "list", "model": ..., "data": [{"index", "label", "probs", "num_classes", "truncated"}],
                      "usage": {"prompt_tokens", "total_tokens"}}
                     label is "ai" or "human"; probs is [P(human), P(ai)]. An input longer than 512 tokens is cut to its
                     first 512 and reported truncated: send paragraphs, not whole pages.

Environment: OCULUS_WEIGHTS (weights dir), OCULUS_SERVED (model id), OCULUS_PORT, OCULUS_BATCH.
"""

import json
import os
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import torch
from torch import nn
from transformers import AutoConfig, AutoModel, AutoTokenizer, PreTrainedModel

WEIGHTS = os.environ.get("OCULUS_WEIGHTS", "/models/oculus")
SERVED = os.environ.get("OCULUS_SERVED", "oculus")
PORT = int(os.environ.get("OCULUS_PORT", "8000"))
BATCH = int(os.environ.get("OCULUS_BATCH", "8"))
MAX_TOKENS = 512
MAX_INPUTS = 256


class DesklibAIDetectionModel(PreTrainedModel):
    """The model card's head: mean-pooled last hidden state into one logit."""

    config_class = AutoConfig

    def __init__(self, config):
        super().__init__(config)
        self.model = AutoModel.from_config(config)
        self.classifier = nn.Linear(config.hidden_size, 1)
        self.post_init()

    def forward(self, input_ids, attention_mask):
        hidden = self.model(input_ids=input_ids, attention_mask=attention_mask)[0]
        mask = attention_mask.unsqueeze(-1).expand(hidden.size()).float()
        pooled = (hidden * mask).sum(dim=1) / mask.sum(dim=1).clamp(min=1e-9)
        return self.classifier(pooled.to(self.classifier.weight.dtype)).squeeze(-1)


state = {"tokenizer": None, "model": None, "device": "cpu", "error": None}
lock = threading.Lock()  # one forward pass at a time


def load():
    try:
        device = "cuda" if torch.cuda.is_available() else "cpu"
        tokenizer = AutoTokenizer.from_pretrained(WEIGHTS)
        model = DesklibAIDetectionModel.from_pretrained(WEIGHTS).to(device).eval()
        state.update(tokenizer=tokenizer, model=model, device=device)
        print(f"oculus: loaded {WEIGHTS} on {device}", flush=True)
    except Exception as e:  # reported by /v1/models so Vesta sees a failed start, not a hang
        state["error"] = repr(e)
        print(f"oculus: load failed: {e!r}", flush=True)


def classify(texts):
    tok, model = state["tokenizer"], state["model"]
    data, used = [], 0
    for start in range(0, len(texts), BATCH):
        chunk = texts[start : start + BATCH]
        full = tok(chunk, add_special_tokens=True)["input_ids"]
        enc = tok(chunk, truncation=True, max_length=MAX_TOKENS, padding=True, return_tensors="pt").to(state["device"])
        with lock, torch.inference_mode():
            p_ai = torch.sigmoid(model(enc["input_ids"], enc["attention_mask"]).float()).tolist()
        for i, p in enumerate(p_ai):
            used += min(len(full[i]), MAX_TOKENS)
            data.append({
                "index": start + i,
                "label": "ai" if p >= 0.5 else "human",
                "probs": [1.0 - p, p],
                "num_classes": 2,
                "truncated": len(full[i]) > MAX_TOKENS,
            })
    return data, used


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body):
        raw = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def error(self, status, message):
        self.reply(status, {"error": {"message": message, "code": status}})

    def do_GET(self):
        if self.path != "/v1/models":
            return self.error(404, "not found")
        if state["error"]:
            return self.error(500, "load failed: " + state["error"])
        if state["model"] is None:
            return self.error(503, "loading model")
        self.reply(200, {"object": "list", "data": [{"id": SERVED, "object": "model", "owned_by": "oculus"}]})

    def do_POST(self):
        if self.path != "/v1/classify":
            return self.error(404, "not found")
        if state["model"] is None:
            return self.error(503, "loading model")
        try:
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
        except ValueError:
            return self.error(400, "body must be JSON")
        texts = body.get("input") if isinstance(body, dict) else None
        if isinstance(texts, str):
            texts = [texts]
        if not isinstance(texts, list) or not texts or not all(isinstance(t, str) and t for t in texts):
            return self.error(400, "input must be a non-empty string or a list of non-empty strings")
        if len(texts) > MAX_INPUTS:
            return self.error(400, f"at most {MAX_INPUTS} inputs per request")
        data, used = classify(texts)
        self.reply(200, {"object": "list", "model": SERVED, "data": data,
                         "usage": {"prompt_tokens": used, "total_tokens": used}})

    def log_message(self, format, *args):  # noqa: A002 - base class name
        pass


if __name__ == "__main__":
    threading.Thread(target=load, daemon=True).start()
    ThreadingHTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
