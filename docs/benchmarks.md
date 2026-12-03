# Measured Pipeline Benchmarks

> **Honesty & Attribution Note (Section 16.3)**: The measurements below are **locally observed** from our Go in-process pipeline + HTTP Mock LHDN harness (`cmd/loadgen`). They are **not** VivaSoft's production figures. VivaSoft's published case study states ~10M/month capacity (~300,000/day, ~3.5/sec) and >3M/month actual volume.

| Profile | Invoices | Batch Size | Wall Time | Measured Throughput | Per-Invoice p50 | Per-Invoice p95 | Per-Invoice p99 |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Sustained Pipeline (In-Memory Store + Mock LHDN HTTP) | 1000 | 50 | 4.316s | 231.7 inv/s | 4.18 ms | 4.84 ms | 5.20 ms |
| Burst Ingest + Pipeline (Batch 200) | 1000 | 200 | 3.799s | 263.2 inv/s | 3.77 ms | 4.26 ms | 4.26 ms |
| Fault-Injected Pipeline (2% Mock LHDN 5xx + Reconciliation) | 300 | 50 | 1.24s | 241.9 inv/s | 4.14 ms | 4.34 ms | 4.34 ms |
