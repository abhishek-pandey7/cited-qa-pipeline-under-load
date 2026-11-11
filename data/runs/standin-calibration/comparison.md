Stand-in replay: 216 calls hit a recording, 0 missed; 60 requests replayed with no miss.

Per step (model calls, ms from send; p50 / p90 / max), like for like: only calls of the requests that replayed fully, on both sides.

| Step | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| understand | 60 / 60 | 466 / 978 / 1757 | 461 / 730 / 1818 | 534 / 1059 / 1818 | 518 / 820 / 1878 |
| decide | 60 / 60 | 601 / 1130 / 2843 | 609 / 1183 / 1724 | 755 / 1449 / 3175 | 796 / 1410 / 1827 |
| draft | 48 / 48 | 476 / 941 / 2305 | 508 / 997 / 1872 | 596 / 1076 / 2371 | 596 / 1260 / 1937 |
| verify | 48 / 48 | 560 / 908 / 1376 | 565 / 1324 / 1546 | 575 / 919 / 1495 | 589 / 1341 / 1566 |

Per request (ms from arrival; p50 / p90 / max). first_token_ms is the release of the checked reply, so it equals total_ms. Both sides leave out the request kept out of timing in excluded.csv (Q12 at s512-ts-k5).

| Requests | n real / stand-in | First token, real | First token, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| all | 59 / 59 | 2696 / 4338 / 8624 | 2696 / 4074 / 5416 | 2696 / 4338 / 8624 | 2696 / 4074 / 5416 |
| fully replayed (same calls as real) | 59 / 59 | 2696 / 4338 / 8624 | 2696 / 4074 / 5416 | 2696 / 4338 / 8624 | 2696 / 4074 / 5416 |

Probe latency test t1 (ms from send; p50 / p90 / max):

| Model | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| openai/gpt-oss-120b | 20 / 20 | 616 / 1083 / 1496 | 696 / 1361 / 1903 | 737 / 1317 / 1700 | 868 / 1730 / 2245 |
| openai/gpt-oss-20b | 20 / 20 | 583 / 937 / 1402 | 652 / 1116 / 1687 | 710 / 1000 / 1898 | 716 / 1147 / 1741 |

Streaming: first content comes before the end, and the gap (end - first content) grows with output length.
Median gap in ms by content tokens, all t1 calls of both models (n in brackets):

| Content tokens | Gap, real | Gap, stand-in |
|---|---|---|
| 0-50 | 31 (12) | 38 (15) |
| 50-150 | 125 (23) | 131 (22) |
| 150-400 | 257 (4) | 342 (3) |
| 400+ | 496 (1) | none sampled (0) |
