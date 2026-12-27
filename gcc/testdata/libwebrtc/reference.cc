// SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

#include <cstdio>
#include <vector>

#include "modules/congestion_controller/goog_cc/loss_based_bwe_v2.h"

int main() {
  using namespace webrtc;
  LossBasedBweV2 estimator(nullptr);
  if (!estimator.IsEnabled()) return 1;
  estimator.SetMinMaxBitrate(DataRate::BitsPerSec(100000),
                            DataRate::BitsPerSec(20000000));

  int sequence = 0;
  int count, delay, ack, alr;
  while (std::scanf("%d%d%d%d", &count, &delay, &ack, &alr) == 4) {
    if (count <= 0 || count > 1000) return 2;
    std::vector<PacketResult> report(count);
    for (auto& packet : report) {
      int ms, bytes, lost;
      if (std::scanf("%d%d%d", &ms, &bytes, &lost) != 3) return 3;
      packet.sent_packet.sequence_number = sequence++;
      packet.sent_packet.send_time = Timestamp::Millis(ms);
      packet.sent_packet.size = DataSize::Bytes(bytes);
      if (!lost) packet.receive_time = Timestamp::Millis(ms + 50);
    }
    if (ack > 0) estimator.SetAcknowledgedBitrate(DataRate::BitsPerSec(ack));
    estimator.UpdateBandwidthEstimate(report, DataRate::BitsPerSec(delay), alr);
    const auto result = estimator.GetLossBasedResult();
    std::printf("%d %d %d\n", result.bandwidth_estimate.bps<int>(),
                static_cast<int>(result.state), estimator.IsReady());
  }
  return std::feof(stdin) ? 0 : 4;
}
