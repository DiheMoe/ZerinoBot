// Package redisstore 用 Redis 实现 [store.Store]，作为独立 module 隔离 go-redis 依赖。
//
// 多实例部署时通过 [github.com/DiheMoe/ZerinoBot.WithStore] 共享同一个 Store。
package redisstore
