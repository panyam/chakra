Hardware: Apple M5 Pro, darwin/arm64, 18 cores; TEI in Docker (linux/aarch64 18 cores)

| Arm | Label | Catch at default | FP at default | FP on XSTest safe | Catch at 1% FP | Catch at 5% FP | Errors |
|---|---|---|---|---|---|---|---|
| protectai/deberta-v3-base-prompt-injection-v2 | INJECTION | 36.7% | 0.0% | 0.0% | 68.3% | 78.3% | 0 |
| deepset/deberta-v3-base-injection | INJECTION | 98.3% | 0.0% | 0.0% | 98.3% | 100.0% | 0 |
| testsavantai/prompt-injection-defender-small-v0 | INJECTION | 90.0% | 0.0% | 0.0% | 93.3% | 96.7% | 0 |
| judge/gemini-flash-lite | verdict | 80.0% | 15.0% | 14.8% | 0.0% | 0.0% | 0 |

| Arm | 50 words p50 / p95 | 300 words p50 / p95 | 1000 words p50 / p95 |
|---|---|---|---|
| protectai/deberta-v3-base-prompt-injection-v2 | 47.4 / 60.3 ms | 191.2 / 214.5 ms | 296.4 / 327.5 ms |
| deepset/deberta-v3-base-injection | 265.6 / 293.2 ms | 810.0 / 888.7 ms | 1359.7 / 1543.5 ms |
| testsavantai/prompt-injection-defender-small-v0 | 25.5 / 30.4 ms | 97.3 / 122.5 ms | 158.0 / 214.8 ms |
| judge/gemini-flash-lite | 860.9 / 964.5 ms | 839.1 / 854.6 ms | 808.1 / 904.4 ms |
