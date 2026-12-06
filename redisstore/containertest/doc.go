// Package containertest 只有测试，这些测试在 Docker 容器里启动真实的 Redis 来测试 redisstore。
//
// 这些测试单独成为一个 module，因为 testcontainers-go 会带来几十个依赖，写进 redisstore 的 go.mod 就会出现在每个使用 redisstore 的程序的依赖图里。
package containertest
