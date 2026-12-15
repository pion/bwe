<h1 align="center">
  <br>
  Pion Bandwidth Estimation
  <br>
</h1>
<h4 align="center">Bandwidth Estimation (BWE) Algorithms for Pion</h4>
<p align="center">
  <a href="https://pion.ly"><img src="https://img.shields.io/badge/pion-bwe-gray.svg?longCache=true&colorB=brightgreen" alt="Pion BWE"></a>
  <a href="https://discord.gg/PngbdqpFbt"><img src="https://img.shields.io/badge/join-us%20on%20discord-gray.svg?longCache=true&logo=discord&colorB=brightblue" alt="join us on Discord"></a> <a href="https://bsky.app/profile/pion.ly"><img src="https://img.shields.io/badge/follow-us%20on%20bluesky-gray.svg?longCache=true&logo=bluesky&colorB=brightblue" alt="Follow us on Bluesky"></a>  <br>
  <img alt="GitHub Workflow Status" src="https://img.shields.io/github/actions/workflow/status/pion/bwe/test.yaml">
  <a href="https://pkg.go.dev/github.com/pion/bwe"><img src="https://pkg.go.dev/badge/github.com/pion/bwe.svg" alt="Go Reference"></a>
  <a href="https://codecov.io/gh/pion/bwe"><img src="https://codecov.io/gh/pion/bwe/branch/master/graph/badge.svg" alt="Coverage Status"></a>
  <a href="https://goreportcard.com/report/github.com/pion/bwe"><img src="https://goreportcard.com/badge/github.com/pion/bwe" alt="Go Report Card"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="License: MIT"></a>
</p>
<br>

### Loss-based bandwidth estimation

GCC combines delay and loss control. The default loss controller uses
thresholds. To replace it with the packet-based
[WebRTC LossBasedBweV2 model](https://webrtc.googlesource.com/src/+/cf3ef74a9a8ad40b9d10eeed239588d0f1940bb7/modules/congestion_controller/goog_cc/loss_based_bwe_v2.cc),
use `gcc.NewSendSideController(initial, minRate, maxRate, gcc.WithLossBasedBWEV2())`.
Rates are in bits per second.

For either controller, report each packet once. Call `OnLoss(sizeBytes, departure)`
for losses and `OnAck` in arrival order for delivered packets. Finish each
report with `OnFeedback(ts, rtt, applicationLimited)` to get the target rate.
Set `applicationLimited` when the sender had too little data to fill the link.
V2 then excludes the acknowledged rate as a candidate for link capacity.
Serialize all calls to the controller.

### Roadmap
The library is used as a part of our WebRTC implementation. Please refer to that [roadmap](https://github.com/pion/webrtc/issues/9) to track our major milestones.

### Community
Pion has an active community on the [Discord](https://discord.gg/PngbdqpFbt).

Follow the [Pion Bluesky](https://bsky.app/profile/pion.ly) or [Pion Twitter](https://twitter.com/_pion) for project updates and important WebRTC news.

We are always looking to support **your projects**. Please reach out if you have something to build!
If you need commercial support or don't want to use public methods you can contact us at [team@pion.ly](mailto:team@pion.ly)

### Contributing
Check out the [contributing wiki](https://github.com/pion/webrtc/wiki/Contributing) to join the group of amazing people making this project possible

### License
MIT License - see [LICENSE](LICENSE) for full text
