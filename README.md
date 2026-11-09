# The Relay

Vaani ML Engineering Intern assignment: a multi-step, cited question-answering pipeline over three arXiv papers, measured against Groq's free tier and a stand-in model service under several load shapes.

**Deadline:** Fri 13 Nov 2026, 6:01 PM IST

## Library (exact versions)

- Attention Is All You Need, arXiv 1706.03762v7
- Moshi: a speech-text foundation model for real-time dialogue, arXiv 2410.00037v1
- Dynamic Chunking for End-to-End Hierarchical Sequence Modeling, arXiv 2507.07955v2

## Deliverables

- [ ] Pipeline (4+ steps, 1+ tool call, 1+ branch or loop, retrieval step)
- [ ] Stand-in model service (slow, fail, rate-limit, degrade under load, stream)
- [ ] Real-service probe runs (latency spread, limits, limit behaviour)
- [ ] Load runs: steady, burst, sustained overload, per-minute limit halved, daily budget exhausted
- [ ] Retrieval settings comparison (3+)
- [ ] 15+ self-written evaluation questions
- [ ] `results.csv` (one row per request, required columns)
- [ ] 2-page write-up with required headings and tables
- [ ] Conversation history with the assistant

Full brief: [docs/brief.md](docs/brief.md)

## Setup

Copy `.env.example` to `.env` and add your Groq key. Never commit `.env`.
