package storetest_test

import "github.com/DiheMoe/ZerinoBot/store/storetest"

// 在自己的 Store 实现的测试文件里调用 Run，例如：
//
//	func TestMyStore(t *testing.T) {
//		storetest.Run(t, func(t *testing.T) store.Store {
//			return newMyStore(t)
//		})
//	}
func ExampleRun() {
	_ = storetest.Run
}
