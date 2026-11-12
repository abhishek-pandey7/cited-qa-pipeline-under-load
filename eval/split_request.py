"""Split one request's total time into waiting, working and retrying, from
its spans in traces.jsonl, and print the span lines as evidence.

    python -I eval/split_request.py <traces.jsonl> <request_id>

  waiting:  queue spans (send_lag, admit) and limiter spans of first attempts
  retrying: backoff spans, failed model attempts (a later attempt of the same
            step and round exists), limiter spans of retry attempts
  working:  everything else: answered model calls, the retrieval tool, local
            steps (policy, check, cache, reply, untracked gaps)
Groq's own queue (usage.queue_time, inside model spans) is shown as part of
working, since our trace sees it only as a model call's time.
"""
import json
import sys

path, rid = sys.argv[1], sys.argv[2]
spans = [json.loads(l) for l in open(path, encoding="utf-8")]
spans = [s for s in spans if s["request_id"] == rid]
last = {}
for s in spans:
    if s["kind"] in ("model", "limiter"):
        k = (s["step"], s.get("round", 0))
        last[k] = max(last.get(k, 0), s.get("attempt", 1))


def cat(s):
    k, a = s["kind"], s.get("attempt", 1)
    key = (s["step"], s.get("round", 0))
    if k == "queue" or (k == "limiter" and a <= 1):
        return "waiting"
    if k == "backoff" or (k == "limiter" and a > 1) or (k == "model" and a < last.get(key, 1)):
        return "retrying"
    return "working"


tot = {"waiting": 0.0, "working": 0.0, "retrying": 0.0}
provider_queue = 0.0
req = None
lines = []
for s in spans:
    a = s.get("attrs") or {}
    if s["kind"] == "request":
        req = s
        continue
    c = cat(s)
    tot[c] += s["dur_ms"]
    if s["kind"] == "model" and c == "working" and a.get("queue_time_ms"):
        provider_queue += a["queue_time_ms"]
    keep = {k: a[k] for k in ("model", "status", "waited_ms", "reason", "hold_for", "hold_turn_in_ms", "redeemed_hold",
                              "kept_booking", "wait_ms", "after", "decision", "first_content_ms", "queue_time_ms",
                              "prompt_tokens", "completion_tokens", "in_flight", "waiting_ahead") if k in a}
    for k in ("queue_time_ms", "hold_turn_in_ms", "waited_ms", "first_content_ms"):
        if k in keep:
            keep[k] = round(keep[k], 1)
    if s["kind"] == "model" and a.get("status") == 429:
        keep["limit_kind"] = a.get("limit_kind")
    lines.append(f"{s['seq']:>3} {s['kind']:<8} {s['step']:<10} r{s.get('round', 0)} a{s.get('attempt', 0)} "
                 f"start {s['start_ms']:>9.1f}  dur {s['dur_ms']:>9.1f}  [{c}] {json.dumps(keep)}")
ra = req["attrs"]
total = req["dur_ms"]
print(f"request {rid}: status {ra['status']}, total_ms {total:.1f}, first_token_ms {ra['first_token_ms']:.1f}, "
      f"draft_first_token_ms {ra.get('draft_first_token_ms')}, retries {ra['retries']}")
for c in ("waiting", "working", "retrying"):
    print(f"  {c:9s} {tot[c]:9.1f} ms  {100 * tot[c] / total:5.1f}%")
print(f"  sum       {sum(tot.values()):9.1f} ms (total {total:.1f})")
print(f"  Groq's own queue inside working model calls: {provider_queue:.1f} ms")
print()
print("\n".join(lines))
print(f"{req['seq']:>3} request  request    start {0:>9.1f}  dur {total:>9.1f}  first_token_ms {ra['first_token_ms']:.1f}")
