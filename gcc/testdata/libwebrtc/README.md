# Native LossBasedBweV2 reference

Run `gcc/testdata/libwebrtc/run.sh` from the repository root on Linux
x86-64 with Clang 21. Normal Go tests require no native dependencies.

The script builds [WebRTC's pinned estimator](https://webrtc.googlesource.com/src/+/cf3ef74a9a8ad40b9d10eeed239588d0f1940bb7/modules/congestion_controller/goog_cc/loss_based_bwe_v2.cc)
against the Shiguredo M160 SDK in a temporary directory. It verifies a
complete outage against known results. With the Go estimator from
[pion/bwe#85](https://github.com/pion/bwe/pull/85) present, it also
compares rate, state and readiness on 10,400 deterministic reports.

Each input report begins with packet count, delay target in bps,
acknowledged rate in bps and an application-limited flag. Each packet
supplies departure time in milliseconds, size in bytes and a loss flag.
The output is one line per report with bitrate in bps, WebRTC's numeric
loss state and the readiness flag.
