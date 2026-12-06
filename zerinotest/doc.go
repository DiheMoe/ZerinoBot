// Package zerinotest 提供不连接真实平台的机器人测试工具。
//
// [New] 启动连接假平台的 [Harness]，用于注入事件（如 [Harness.GroupAtMessage]、[Harness.PushAndWait]、[Harness.Push]）、检查输出（[Harness.Sent]、[Harness.Texts]、[Harness.Requests]）以及定制平台响应（[Harness.Stub]、[Harness.FailNext]）。
// 未通过 [Harness.Errors] 取走的 handler 错误和 panic 会在测试结束时导致失败，在 synctest.Test 中自动使用假时间。
package zerinotest
