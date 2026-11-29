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

// compiledModuleObservation captures a plugin's compiled-module lease lifecycle.
type compiledModuleObservation struct {
	// pluginID is the plugin owning the compiled-code lease.
	pluginID string
	// instanceID distinguishes overlapping plugin versions.
	instanceID uint64
	// key identifies a compiled binary and execution configuration.
	key string
	// bytes is the source WASM binary size, not generated machine code.
	bytes uint64
	// removed indicates the lease has been released.
	removed bool
}

// compiledModuleObserverStub records compiled-module ownership transitions.
type compiledModuleObserverStub struct {
	// mu serializes guest load and unload observations.
	mu sync.Mutex
	// observations tracks creation and removal of guest compiled-code leases.
	observations []compiledModuleObservation
}

// ObservePluginCompiledModule records one newly loaded plugin lease.
func (o *compiledModuleObserverStub) ObservePluginCompiledModule(pluginID string, instanceID uint64, key string, sourceBytes uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.observations = append(o.observations, compiledModuleObservation{pluginID: pluginID, instanceID: instanceID, key: key, bytes: sourceBytes})
}

// RemovePluginCompiledModule records an unloaded plugin lease.
func (o *compiledModuleObserverStub) RemovePluginCompiledModule(pluginID string, instanceID uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.observations = append(o.observations, compiledModuleObservation{pluginID: pluginID, instanceID: instanceID, removed: true})
}

// snapshot returns an independent copy of compiler measurements for assertions.
func (o *compiledModuleObserverStub) snapshot() []compiledModuleObservation {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.observations)
}

func TestCompiledModuleObserverTracksLoadAndClose(t *testing.T) {
	t.Parallel()

	observer := &compiledModuleObserverStub{}
	instance, archiveBytes := runtimeFixtureWithOptions(t, "preprocess", wasm.Limits{}, wasm.WithCompiledModuleObserver(observer))
	pkg, err := pluginpackage.Read(archiveBytes)
	require.NoError(t, err)
	events := observer.snapshot()
	require.Len(t, events, 1)
	loaded := events[0]
	assert.Equal(t, "io.example.fixture", loaded.pluginID)
	assert.NotZero(t, loaded.instanceID)
	assert.NotEmpty(t, loaded.key)
	assert.Positive(t, loaded.bytes)
	assert.Equal(t, uint64(len(pkg.WASM())), loaded.bytes)
	assert.False(t, loaded.removed)

	// A trapped guest may restart, but its compiled code remains leased until Close.
	_, err = instance.Contributions().Preprocessors[0].Preprocess(plugin.Context{}, "trap")
	require.Error(t, err)
	assert.Len(t, observer.snapshot(), 1)

	require.NoError(t, instance.Close(context.Background()))
	events = observer.snapshot()
	require.Len(t, events, 2)
	assert.Equal(t, loaded.instanceID, events[1].instanceID)
	assert.True(t, events[1].removed)

	// Closing a module again must not publish a second removal.
	require.NoError(t, instance.Close(context.Background()))
	assert.Len(t, observer.snapshot(), 2)
}

func TestDeclarativePluginDoesNotObserveCompiledModules(t *testing.T) {
	t.Parallel()

	observer := &compiledModuleObserverStub{}
	runtime, err := wasm.New(context.Background(), wasm.Limits{}, wasm.WithCompiledModuleObserver(observer))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	pkg, err := pluginpackage.Read(declarativeArchive(t))
	require.NoError(t, err)
	instance, err := runtime.Load(context.Background(), pkg)
	require.NoError(t, err)
	require.NoError(t, instance.Close(context.Background()))
	assert.Empty(t, observer.snapshot())
}

func TestCompiledModuleObserverDistinguishesInterpreterInstances(t *testing.T) {
	t.Parallel()

	observer := &compiledModuleObserverStub{}
	for range 2 {
		runtimeFixtureWithOptions(t, "preprocess", wasm.Limits{}, wasm.WithInterpreter(), wasm.WithCompiledModuleObserver(observer))
	}

	events := observer.snapshot()
	require.Len(t, events, 2)
	assert.NotEqual(t, events[0].instanceID, events[1].instanceID)
	assert.NotEqual(t, events[0].key, events[1].key)
	assert.Equal(t, events[0].bytes, events[1].bytes)
}
