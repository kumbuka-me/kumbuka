package metrics

// wasmInstanceState records the most recently sampled state of a single guest.
type wasmInstanceState struct {
	// active indicates whether the module is currently instantiated.
	active bool
	// memoryBytes measures addressable linear memory, not resident memory.
	memoryBytes uint64
}

// wasmPluginState aggregates all concurrently retained versions of one plugin.
type wasmPluginState struct {
	// instances separates old and new versions during upgrades.
	instances map[uint64]wasmInstanceState
	// peak is the highest observed combined live guest-memory total.
	peak uint64
}

// ObservePluginWASMInstance records a guest's current linear-memory size and active state.
func (r *Registry) ObservePluginWASMInstance(pluginID string, instanceID uint64, active bool, memoryBytes uint64) {
	if !r.enabled {
		return
	}

	r.wasmMu.Lock()
	defer r.wasmMu.Unlock()

	state := r.wasmPlugins[pluginID]
	if state == nil {
		state = &wasmPluginState{instances: make(map[uint64]wasmInstanceState)}
		r.wasmPlugins[pluginID] = state
	}
	if !active {
		memoryBytes = 0
	}
	state.instances[instanceID] = wasmInstanceState{active: active, memoryBytes: memoryBytes}
	r.publishWASMState(pluginID, state)
}

// RemovePluginWASMInstance forgets one unloaded guest without hiding other active plugin versions.
func (r *Registry) RemovePluginWASMInstance(pluginID string, instanceID uint64) {
	if !r.enabled {
		return
	}

	r.wasmMu.Lock()
	defer r.wasmMu.Unlock()

	state := r.wasmPlugins[pluginID]
	if state == nil {
		return
	}
	delete(state.instances, instanceID)
	if len(state.instances) == 0 {
		delete(r.wasmPlugins, pluginID)
		r.pluginWASMMemory.DeleteLabelValues(pluginID)
		r.pluginWASMActive.DeleteLabelValues(pluginID)
		r.pluginWASMMemoryPeak.DeleteLabelValues(pluginID)
		return
	}
	r.publishWASMState(pluginID, state)
}

// publishWASMState refreshes all three gauges while the registry's WASM lock is held.
func (r *Registry) publishWASMState(pluginID string, state *wasmPluginState) {
	var active int
	var bytes uint64
	for _, instance := range state.instances {
		if instance.active {
			active++
			bytes += instance.memoryBytes
		}
	}
	if bytes > state.peak {
		state.peak = bytes
	}
	r.pluginWASMMemory.WithLabelValues(pluginID).Set(float64(bytes))
	r.pluginWASMActive.WithLabelValues(pluginID).Set(float64(active))
	r.pluginWASMMemoryPeak.WithLabelValues(pluginID).Set(float64(state.peak))
}
