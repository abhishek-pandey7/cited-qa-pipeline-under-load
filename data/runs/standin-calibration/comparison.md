Stand-in replay: 143 calls hit a recording, 37 missed; 27 requests replayed with no miss.

Per step (model calls, ms from send; p50 / p90 / max). Stand-in: replay hits only.

| Step | n real / stand-in | First content, real | First content, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| understand | 60 / 60 | 466 / 978 / 1757 | 501 / 1151 / 1566 | 534 / 1059 / 1818 | 565 / 1219 / 1663 |
| decide | 60 / 31 | 601 / 1130 / 2843 | 505 / 1071 / 1381 | 755 / 1449 / 3175 | 662 / 1445 / 1938 |
| draft | 48 / 28 | 476 / 941 / 2305 | 502 / 1318 / 1988 | 596 / 1076 / 2371 | 623 / 1455 / 2058 |
| verify | 48 / 24 | 560 / 908 / 1376 | 583 / 912 / 1218 | 575 / 919 / 1495 | 610 / 985 / 1234 |

Per request (ms from arrival; p50 / p90 / max). first_token_ms is the release of the checked reply, so it equals total_ms.

| Requests | n real / stand-in | First token, real | First token, stand-in | Total, real | Total, stand-in |
|---|---|---|---|---|---|
| all | 59 / 60 | 2696 / 4338 / 8624 | 1933 / 3885 / 5638 | 2696 / 4338 / 8624 | 1933 / 3885 / 5638 |
| fully replayed (same calls as real) | 27 / 27 | 2837 / 4403 / 8624 | 2976 / 4208 / 5638 | 2837 / 4403 / 8624 | 2976 / 4208 / 5638 |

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
| 400+ | 496 (1) | 0 (0) |
