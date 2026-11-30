package llm

import "sync/atomic"

// ProviderSnapshot is an immutable snapshot of live LLM/image clients, model names,
// pricing table, and non-secret gateway metadata. In-flight runs capture one snapshot
// at start and complete safely on it even if an admin hot-swaps configuration mid-run.
type ProviderSnapshot struct {
	Chat       Client
	Image      ImageClient
	Models     Models
	ImageModel string
	Pricing    *PricingTable
	Version    int
	BaseURL    string
	KeyLast4   string
	Source     string
}

// Provider holds an atomically swappable ProviderSnapshot for lock-free reads.
type Provider struct {
	cur atomic.Pointer[ProviderSnapshot]
}

func normalizeSnapshot(in *ProviderSnapshot) *ProviderSnapshot {
	if in == nil {
		return &ProviderSnapshot{
			Pricing: DefaultPricingTable(),
			Source:  "none",
		}
	}
	cp := *in
	if cp.Pricing == nil {
		cp.Pricing = DefaultPricingTable()
	}
	if cp.Source == "" {
		cp.Source = "none"
	}
	return &cp
}

// NewProvider initializes a Provider with an initial snapshot (or an unconfigured empty snapshot if nil).
func NewProvider(initial *ProviderSnapshot) *Provider {
	p := &Provider{}
	p.cur.Store(normalizeSnapshot(initial))
	return p
}

// Current returns the currently active ProviderSnapshot. Never returns nil.
func (p *Provider) Current() *ProviderSnapshot {
	if p == nil {
		return normalizeSnapshot(nil)
	}
	if snap := p.cur.Load(); snap != nil {
		return snap
	}
	return normalizeSnapshot(nil)
}

// Swap atomically replaces the active ProviderSnapshot.
func (p *Provider) Swap(next *ProviderSnapshot) {
	if p == nil {
		return
	}
	p.cur.Store(normalizeSnapshot(next))
}

// Configured reports whether a live chat LLM client is currently active.
func (p *Provider) Configured() bool {
	snap := p.Current()
	return snap != nil && snap.Chat != nil
}

// Models returns the active fast/strong model names.
func (p *Provider) Models() Models {
	return p.Current().Models
}

// Pricing returns the active pricing table (never nil).
func (p *Provider) Pricing() *PricingTable {
	snap := p.Current()
	if snap == nil || snap.Pricing == nil {
		return DefaultPricingTable()
	}
	return snap.Pricing
}
