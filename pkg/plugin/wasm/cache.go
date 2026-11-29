package wasm

import (
	"context"
	"crypto/sha256"
	"sync"

	"github.com/tetratelabs/wazero"
)

// Share immutable compiled modules only while live instances own them. Enabled
// plugins stay warm; the last lease releases replaced or disabled code immediately.
var retainedCode []*codeEntry
var codeMu sync.Mutex

// codeEntry owns one cached compiled module and its active lease count.
type codeEntry struct {
	// digest identifies the validated plugin package content.
	digest [32]byte
	// pages records the guest memory limit used to compile this entry.
	pages uint32
	// module holds the active WebAssembly module instance.
	module wazero.CompiledModule
	// refs counts active instances leasing this compiled module.
	refs int
}

// compiledLease keeps cached compiled code alive while an instance uses it.
type compiledLease struct {
	// CompiledModule embeds compiled module behavior in compiled lease.
	wazero.CompiledModule
	// entry points to the cached compiled module being leased.
	entry *codeEntry
	// once guarantees that a compiled lease is released at most once.
	once sync.Once
}

// Close releases resources held by the receiver.
func (l *compiledLease) Close(ctx context.Context) error {
	var err error
	l.once.Do(func() {
		if l.entry == nil {
			err = l.CompiledModule.Close(ctx)
			return
		}

		err = releaseCompiledCode(ctx, l.entry)
		l.CompiledModule = nil
		l.entry = nil
	})
	return err
}

// releaseCompiledCode closes the final lease under the cache lock so a new
// acquisition cannot race deletion of the shared engine's compiled code.
func releaseCompiledCode(ctx context.Context, entry *codeEntry) error {
	codeMu.Lock()
	defer codeMu.Unlock()
	entry.refs--
	if entry.refs != 0 {
		return nil
	}
	for index, cached := range retainedCode {
		if cached == entry {
			retainedCode = append(retainedCode[:index], retainedCode[index+1:]...)
			break
		}
	}
	err := entry.module.Close(ctx)
	entry.module = nil
	return err
}

// compile prepares guest code. Compiler mode reuses immutable compiled modules across runtimes and single-flights cache misses; interpreter modules stay runtime-local because interpreter runtimes do not share a compilation engine.
func (r *Runtime) compile(ctx context.Context, binary []byte) (*compiledLease, error) {
	// Interpreter runtimes don't share an engine through wazero's compilation
	// cache, so their prepared modules stay owned by the creating runtime.
	if r.interpreter {
		module, err := r.engine.CompileModule(ctx, binary)
		if err != nil {
			return nil, err
		}
		if err := validateABI(module); err != nil {
			_ = module.Close(ctx)
			return nil, err
		}
		return &compiledLease{CompiledModule: module}, nil
	}

	digest := sha256.Sum256(binary)
	if lease := retainedLease(digest, r.limits.MemoryPages); lease != nil {
		return lease, nil
	}

	select {
	case compilationGate <- struct{}{}:
		defer func() { <-compilationGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// Another runtime may have populated the cache while this caller waited.
	if lease := retainedLease(digest, r.limits.MemoryPages); lease != nil {
		return lease, nil
	}

	module, err := r.engine.CompileModule(ctx, binary)
	if err != nil {
		return nil, err
	}
	if err := validateABI(module); err != nil {
		_ = module.Close(ctx)
		return nil, err
	}

	entry := retainCompiledCode(digest, r.limits.MemoryPages, module)

	return &compiledLease{CompiledModule: module, entry: entry}, nil
}

// retainCompiledCode records the first active owner of a compiled module.
func retainCompiledCode(digest [32]byte, pages uint32, module wazero.CompiledModule) *codeEntry {
	codeMu.Lock()
	defer codeMu.Unlock()
	entry := &codeEntry{digest: digest, pages: pages, module: module, refs: 1}
	retainedCode = append(retainedCode, entry)
	return entry
}

// retainedLease returns a lease for cached code and promotes it to the most recently used position. The caller receives its own reference count.
func retainedLease(digest [32]byte, pages uint32) *compiledLease {
	codeMu.Lock()
	defer codeMu.Unlock()

	for index, entry := range retainedCode {
		if entry.digest != digest || entry.pages != pages {
			continue
		}
		copy(retainedCode[index:], retainedCode[index+1:])
		retainedCode[len(retainedCode)-1] = entry
		entry.refs++
		return &compiledLease{CompiledModule: entry.module, entry: entry}
	}

	return nil
}
