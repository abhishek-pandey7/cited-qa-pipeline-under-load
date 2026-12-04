# Cited QA Pipeline Under Load

Vaani ML Engineering Intern assignment: a multi-step, cited question-answering pipeline over three arXiv papers, measured against Groq's free tier and a stand-in model service under several load shapes.

The write-up is [docs/writeup.md](docs/writeup.md). The brief is [docs/brief.md](docs/brief.md).

## Library (exact versions)

- Attention Is All You Need, arXiv 1706.03762v7
- Moshi: a speech-text foundation model for real-time dialogue, arXiv 2410.00037v1
- Dynamic Chunking for End-to-End Hierarchical Sequence Modeling, arXiv 2507.07955v2

## Deliverables

- [x] Pipeline: understand (gpt-oss-20b), retrieve (BM25 tool), decide and draft (gpt-oss-120b), verify (20b), with a refuse branch, a redraft loop and a fallback setting. `cmd/relay`, `internal/relay`
- [x] Stand-in model service: slow, fails, refuses at a limit, slower under load, streams. `cmd/standin`, `internal/standin`, [docs/standin.md](docs/standin.md)
- [x] Real-service probe: 92 calls for latency, limits and limit behaviour. `cmd/probe`, `data/probe/probe.jsonl`
- [x] Load runs: steady, burst, sustained overload, per-minute limit halved, daily budget exhausted, and a retries on/off pair. `cmd/loadtest`, `config/load.json`, `data/runs/load/`
- [x] Retrieval settings comparison: three settings (Table 3)
- [x] 20 self-written evaluation questions: `eval/questions.csv`, graded by `eval/grading.py`
- [x] `results.csv`: one row per request, the brief's columns first: `data/results.csv`
- [x] Write-up with the required headings and tables: [docs/writeup.md](docs/writeup.md); every table with the rule for each cell: [docs/tables.md](docs/tables.md)
- [x] Conversation history with the assistant: in the submission folder

## Where things are

| Path | What |
|---|---|
| `cmd/relay` | Runs the pipeline over the questions (real Groq only with `-allow-real`) |
| `cmd/standin` | The stand-in model service |
| `cmd/loadtest` | Open-loop load scenarios against in-process stand-ins |
| `cmd/probe` | The real-service probe |
| `internal/relay` | Pipeline, limiter (`limiter.go`), limit policy (`fitBudget` in `pipeline.go`), prompts |
| `config/relay.json`, `config/standin.json`, `config/load.json` | Every setting, each with a note saying where its value came from |
| `retrieval/bm25.py`, `ingest/` | The retrieval tool, and fetching and splitting the papers |
| `eval/` | Questions, grading, `make_tables.py`, `split_request.py`, `decisions.md` (the decision log) |
| `docs/policy.md` | Limit and retry policy |
| `docs/slow-request.md` | Heading 4's split of slow requests |
| `data/probe/` | Raw probe log |
| `data/runs/` | Raw runs: the real eval run, the stand-in calibration replay, every load run (`results.csv`, `traces.jsonl`, `answers.jsonl` each) |

## Setup

- Go 1.22 or later, and Python 3 with `pip install -r requirements.txt`.
- Copy `.env.example` to `.env` and add your own Groq key; `cmd/relay` and `cmd/probe` read it from `GROQ_API_KEY`. Never commit `.env`.
- The papers and indexes aren't in the repo. Fetch and build them:

```
python -I ingest/fetch_papers.py                     # download the three papers at the exact versions
python -I ingest/ingest.py                           # 512-token pieces: data/index/s512-o64
python -I ingest/ingest.py --size 256 --overlap 32   # 256-token pieces: data/index/s256-o32
```

## Reproduce without calling Groq

```
go test ./...
python -I -m pytest -q eval retrieval
python -I eval/make_tables.py --all                  # Tables 1, 2a, 2b, 3 from data/results.csv
python -I eval/split_request.py data/runs/load/overload-faults-retries/traces.jsonl <request_id>
go run ./cmd/loadtest -plan                          # capacity and every scenario's plan, no runs
go run ./cmd/loadtest -scenarios steady -smoke 10 -out data/runs/try   # first 10 arrivals of one scenario
```

The pipeline against the stand-in: start `go run ./cmd/standin` (it listens on 127.0.0.1:18090), then in another terminal, with `GROQ_API_KEY` set to any value:

```
go run ./cmd/relay -scenario try -ids Q01,Q06 -base-url http://127.0.0.1:18090/openai/v1 -out data/runs/try
```

Calls to the real Groq API need `-allow-real` and use the account's daily budget; `-dry-run` prints the plan and its projected tokens first.
