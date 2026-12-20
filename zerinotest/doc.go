// Package zerinotest 提供不连接真实平台的机器人测试工具。
//
// [New] 启动连接假平台的 [Harness]，用于注入事件（如 [Harness.GroupAtMessage]、[Harness.PushAndWait]、[Harness.Push]）、检查输出（[Harness.Sent]、[Harness.Texts]、[Harness.Requests]）以及定制平台响应（[Harness.Stub]、[Harness.FailNext]）。
// 未通过 [Harness.Errors] 取走的 handler 错误和 panic 会在测试结束时导致失败，在 synctest.Test 中自动使用假时间。
//
// 假平台像真实平台一样拒收同一条消息上用过的 msg_seq，返回错误码 40054005（满足 errors.Is(err, api.ErrDuplicateMsgSeq)），不记入 [Harness.Sent]。
// 用 [Harness.Stub] 或 [Harness.FailNext] 应答的请求和流式消息的分片不检查，也不记下用过的序号。
package zerinotest
