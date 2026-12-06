// Package store 定义 zerino 保存运行状态用的键值存储。
//
// 单实例部署用 [NewMemory]。
// 多个实例部署时，所有实例必须使用同一个共享的 Store，比如 redisstore 提供的实现。
// 程序的几个部分共用一个 Store 时，用 [WithPrefix] 给每个部分的 key 加上不同的前缀。
package store
