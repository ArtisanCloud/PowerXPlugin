package storetest_test

import (
	"testing"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/storetest"
)

func TestMemoryStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) ac.ContextStore { return ac.NewMemoryStore() })
}
