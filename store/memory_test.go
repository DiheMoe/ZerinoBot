package store_test

import (
	"testing"

	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/store/storetest"
)

func TestMemoryContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemory() })
}
