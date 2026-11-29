package metrics

// compiledModuleState identifies one live compiled-module lease and its input binary size.
type compiledModuleState struct {
	// key distinguishes compiled code by content, guest memory limit and interpreter mode.
	key string
	// sourceBytes is the original WASM binary length, not generated native code.
	sourceBytes uint64
}

// ObservePluginCompiledModule records a plugin's lease on a compiled code image.
// Multiple versions or plugins sharing the same key do not double-count unique input sizes.
func (r *Registry) ObservePluginCompiledModule(pluginID string, instanceID uint64, moduleKey string, sourceBytes uint64) {
	if !r.enabled {
		return
	}

	r.compiledMu.Lock()
	defer r.compiledMu.Unlock()

	instances := r.compiledPlugins[pluginID]
	if instances == nil {
		instances = make(map[uint64]compiledModuleState)
		r.compiledPlugins[pluginID] = instances
	}
	instances[instanceID] = compiledModuleState{key: moduleKey, sourceBytes: sourceBytes}
	r.publishCompiledModules()
}

// RemovePluginCompiledModule drops the closed instance's lease and removes unused metric labels.
func (r *Registry) RemovePluginCompiledModule(pluginID string, instanceID uint64) {
	if !r.enabled {
		return
	}

	r.compiledMu.Lock()
	defer r.compiledMu.Unlock()

	instances := r.compiledPlugins[pluginID]
	if instances == nil {
		return
	}
	if _, exists := instances[instanceID]; !exists {
		return
	}

	delete(instances, instanceID)
	if len(instances) == 0 {
		delete(r.compiledPlugins, pluginID)
		r.pluginCompiledModules.DeleteLabelValues(pluginID)
		r.pluginCompiledSourceBytes.DeleteLabelValues(pluginID)
		r.pluginCompiledLeases.DeleteLabelValues(pluginID)
	}
	r.publishCompiledModules()
}

// publishCompiledModules refreshes per-plugin and process-wide gauges under the compiled-code lock.
func (r *Registry) publishCompiledModules() {
	allModules := make(map[string]uint64)
	var leases int

	for pluginID, instances := range r.compiledPlugins {
		unique := make(map[string]uint64)
		for _, module := range instances {
			unique[module.key] = module.sourceBytes
			allModules[module.key] = module.sourceBytes
		}

		var sourceBytes uint64
		for _, bytes := range unique {
			sourceBytes += bytes
		}
		r.pluginCompiledModules.WithLabelValues(pluginID).Set(float64(len(unique)))
		r.pluginCompiledSourceBytes.WithLabelValues(pluginID).Set(float64(sourceBytes))
		r.pluginCompiledLeases.WithLabelValues(pluginID).Set(float64(len(instances)))
		leases += len(instances)
	}

	var sourceBytes uint64
	for _, bytes := range allModules {
		sourceBytes += bytes
	}
	r.compiledModules.Set(float64(len(allModules)))
	r.compiledSourceBytes.Set(float64(sourceBytes))
	r.compiledLeases.Set(float64(leases))
}
