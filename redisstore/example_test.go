package redisstore_test

import (
	"github.com/redis/go-redis/v9"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/redisstore"
)

// 多个实例连接同一个 Redis，同一个事件只会被其中一个实例处理。
func ExampleNew() {
	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	defer rdb.Close()
	bot := zerino.New("app-id", "app-secret", zerino.WithStore(redisstore.New(rdb)))
	_ = bot
}
