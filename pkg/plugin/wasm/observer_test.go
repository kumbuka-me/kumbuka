package wasm_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kumbuka-me/kumbuka/pkg/plugin"
	"github.com/kumbuka-me/kumbuka/pkg/plugin/wasm"
	"github.com/kumbuka-me/sdk/pluginpackage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// invocationObservation captures one executable plugin call observed by the runtime.
type invocationObservation struct {
	// pluginID is the manifest ID of the invoked plugin.
	pluginID string
	// moduleID is the manifest module ID of the invocation.
	moduleID string
	// stage is the SDK render stage used for the invocation.
	stage string
	// duration is the end-to-end runtime call duration.
	duration time.Duration
	// err is the invocation result reported to the observer.
	err error
}

// invocationObserverStub records executable plugin invocation observations.
type invocationObserverStub struct {
	// mu protects observations written by plugin calls.
	mu sync.Mutex
	// observations contains calls observed by the test double.
	observations []invocationObservation
}

// ObservePluginInvocation records one completed executable plugin call.
func (o *invocationObserverStub) ObservePluginInvocation(pluginID, moduleID, stage string, duration time.Duration, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.observations = append(o.observations, invocationObservation{
		pluginID: pluginID,
		moduleID: moduleID,
		stage:    stage,
		duration: duration,
		err:      err,
	})
}

func TestInvocationObserverReceivesPluginCall(t *testing.T) {
	t.Parallel()

	observer := &invocationObserverStub{}
	instance, _ := runtimeFixtureWithOptions(
		t,
		"preprocess",
		wasm.Limits{},
		wasm.WithInvocationObserver(observer),
	)

	_, err := instance.Contributions().Preprocessors[0].Preprocess(plugin.Context{}, "text")
	require.NoError(t, err)

	observer.mu.Lock()
	defer observer.mu.Unlock()
	require.Len(t, observer.observations, 1)
	assert.Equal(t, "io.example.fixture", observer.observations[0].pluginID)
	assert.Equal(t, "fixture", observer.observations[0].moduleID)
	assert.Equal(t, "preprocess", observer.observations[0].stage)
	assert.Greater(t, observer.observations[0].duration, time.Duration(0))
	assert.NoError(t, observer.observations[0].err)
}

// memoryObservation captures the latest state of one executable guest.
type memoryObservation struct {
	// pluginID identifies the plugin that owns the guest.
	pluginID string
	// instanceID distinguishes concurrent versions of the same plugin.
	instanceID uint64
	// active is true while the guest reactor is instantiated.
	active bool
	// bytes is the measured size of guest linear memory.
	bytes uint64
	// removed marks the instance's final cleanup.
	removed bool
}

// memoryObserverStub records guest lifecycle events alongside invocations.
type memoryObserverStub struct {
	// invocationObserverStub records executable calls alongside memory transitions.
	invocationObserverStub
	// memoryMu protects guest-memory observations.
	memoryMu sync.Mutex
	// memoryEvents records samples and guest removals in order.
	memoryEvents []memoryObservation
}

// ObservePluginWASMInstance records a live or discarded guest sample.
func (o *memoryObserverStub) ObservePluginWASMInstance(pluginID string, instanceID uint64, active bool, memoryBytes uint64) {
	o.memoryMu.Lock()
	defer o.memoryMu.Unlock()
	o.memoryEvents = append(o.memoryEvents, memoryObservation{pluginID: pluginID, instanceID: instanceID, active: active, bytes: memoryBytes})
}

// RemovePluginWASMInstance records removal of the unloaded guest.
func (o *memoryObserverStub) RemovePluginWASMInstance(pluginID string, instanceID uint64) {
	o.memoryMu.Lock()
	defer o.memoryMu.Unlock()
	o.memoryEvents = append(o.memoryEvents, memoryObservation{pluginID: pluginID, instanceID: instanceID, removed: true})
}

// memorySnapshot copies the observed guest transitions without holding the lock during assertions.
func (o *memoryObserverStub) memorySnapshot() []memoryObservation {
	o.memoryMu.Lock()
	defer o.memoryMu.Unlock()
	return slices.Clone(o.memoryEvents)
}

func TestWASMMemoryObserverTracksInitializationInvocationRecoveryAndClose(t *testing.T) {
	t.Parallel()

	observer := &memoryObserverStub{}
	instance, _ := runtimeFixtureWithOptions(t, "preprocess", wasm.Limits{}, wasm.WithInvocationObserver(observer), wasm.WithMemoryObserver(observer))
	guest := instance.Contributions().Preprocessors[0]

	events := observer.memorySnapshot()
	require.Len(t, events, 1)
	initial := events[0]
	assert.Equal(t, "io.example.fixture", initial.pluginID)
	assert.NotZero(t, initial.instanceID)
	assert.True(t, initial.active)
	assert.Positive(t, initial.bytes)

	_, err := guest.Preprocess(plugin.Context{}, "healthy")
	require.NoError(t, err)
	events = observer.memorySnapshot()
	require.Len(t, events, 2)
	invoked := events[1]
	assert.Equal(t, initial.instanceID, invoked.instanceID)
	assert.True(t, invoked.active)
	assert.GreaterOrEqual(t, invoked.bytes, initial.bytes)

	_, err = guest.Preprocess(plugin.Context{}, "trap")
	require.Error(t, err)
	events = observer.memorySnapshot()
	discarded := events[len(events)-1]
	assert.Equal(t, initial.instanceID, discarded.instanceID)
	assert.False(t, discarded.active)
	assert.Zero(t, discarded.bytes)

	_, err = guest.Preprocess(plugin.Context{}, "healthy")
	require.NoError(t, err)
	events = observer.memorySnapshot()
	recovered := events[len(events)-1]
	assert.Equal(t, initial.instanceID, recovered.instanceID)
	assert.True(t, recovered.active)
	assert.Positive(t, recovered.bytes)

	require.NoError(t, instance.Close(context.Background()))
	events = observer.memorySnapshot()
	removed := events[len(events)-1]
	assert.Equal(t, initial.instanceID, removed.instanceID)
	assert.True(t, removed.removed)
}

func TestDeclarativePluginDoesNotRegisterWASMMemory(t *testing.T) {
	t.Parallel()

	observer := &memoryObserverStub{}
	runtime, err := wasm.New(context.Background(), wasm.Limits{}, wasm.WithInvocationObserver(observer), wasm.WithMemoryObserver(observer))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	pkg, err := pluginpackage.Read(declarativeArchive(t))
	require.NoError(t, err)
	instance, err := runtime.Load(context.Background(), pkg)
	require.NoError(t, err)
	require.NoError(t, instance.Close(context.Background()))
	assert.Empty(t, observer.memorySnapshot())
}
