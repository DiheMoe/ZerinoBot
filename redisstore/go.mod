module github.com/DiheMoe/ZerinoBot/redisstore

go 1.26.0

require (
	github.com/DiheMoe/ZerinoBot v0.1.0
	github.com/redis/go-redis/v9 v9.24.1
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

// 使用者构建时会忽略 replace，按 require 写的版本下载已经发布的核心 module，而在本仓库里开发时，replace 让 redisstore 使用本地的核心代码。
replace github.com/DiheMoe/ZerinoBot => ../
