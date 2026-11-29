package wasm

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tetratelabs/wazero"
)

type closingModule struct {
	wazero.CompiledModule
	closes atomic.Int32
}

func (m *closingModule) Close(context.Context) error { m.closes.Add(1); return nil }

func TestCompiledCodeLivesUntilLastOwnerCloses(t *testing.T) {
	ctx := context.Background()
	module := &closingModule{}
	digest := [32]byte{1}
	entry := retainCompiledCode(digest, 1024, module)
	first := &compiledLease{CompiledModule: module, entry: entry}
	second := retainedLease(digest, 1024)
	require.NotNil(t, second)
	require.Nil(t, retainedLease(digest, 512), "different memory limits must not share code")
	require.NoError(t, first.Close(ctx))
	require.Zero(t, module.closes.Load(), "an active request owner still needs this code")
	require.NoError(t, second.Close(ctx))
	require.EqualValues(t, 1, module.closes.Load())
	require.Nil(t, retainedLease(digest, 1024), "unused versions must not remain cached")
	require.NoError(t, second.Close(ctx))
	require.EqualValues(t, 1, module.closes.Load())
}

func TestCompiledCodeConcurrentOwners(t *testing.T) {
	ctx := context.Background()
	module := &closingModule{}
	digest := [32]byte{2}
	entry := retainCompiledCode(digest, 1024, module)
	owner := &compiledLease{CompiledModule: module, entry: entry}
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			lease := retainedLease(digest, 1024)
			if lease == nil {
				t.Error("live code disappeared")
				return
			}
			if err := lease.Close(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	require.Zero(t, module.closes.Load())
	require.NoError(t, owner.Close(ctx))
	require.EqualValues(t, 1, module.closes.Load())
}

func TestCompiledCodeKeyIncludesBinaryAndExecutionConfiguration(t *testing.T) {
	t.Parallel()

	key := compiledCodeKey([]byte("first"), 1024, false)
	require.Equal(t, key, compiledCodeKey([]byte("first"), 1024, false))
	require.NotEqual(t, key, compiledCodeKey([]byte("second"), 1024, false))
	require.NotEqual(t, key, compiledCodeKey([]byte("first"), 512, false))
	require.NotEqual(t, key, compiledCodeKey([]byte("first"), 1024, true))
}
