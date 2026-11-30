package llm

import (
	"math"
	"strings"
)

// USDMicrosPerCredit is the USD microdollar value of one credit ($0.01 USD = 10,000 micros).
// 100 credits = $1.00 USD.
const USDMicrosPerCredit int64 = 10_000

const (
	defaultFastInputPer1MUSD   = 0.50
	defaultFastOutputPer1MUSD  = 2.00
	defaultStrongInputPer1MUSD = 2.50
	defaultStrongOutputPer1M   = 10.00
	defaultImagePerUnitUSD     = 0.015
)

// ModelRate holds per-model USD pricing rates.
type ModelRate struct {
	InputPer1MUSD   float64 `json:"input_per_1m_usd"`
	OutputPer1MUSD  float64 `json:"output_per_1m_usd"`
	ImagePerUnitUSD float64 `json:"image_per_unit_usd"`
}

// PricingConfig represents the five admin-configurable USD pricing parameters.
type PricingConfig struct {
	FastInputPer1MUSD    float64 `json:"fast_input_per_1m_usd"`
	FastOutputPer1MUSD   float64 `json:"fast_output_per_1m_usd"`
	StrongInputPer1MUSD  float64 `json:"strong_input_per_1m_usd"`
	StrongOutputPer1MUSD float64 `json:"strong_output_per_1m_usd"`
	ImagePerUnitUSD      float64 `json:"image_per_unit_usd"`
}

// DefaultPricingConfig returns the default AppKitchen USD pricing config.
func DefaultPricingConfig() PricingConfig {
	return PricingConfig{
		FastInputPer1MUSD:    defaultFastInputPer1MUSD,
		FastOutputPer1MUSD:   defaultFastOutputPer1MUSD,
		StrongInputPer1MUSD:  defaultStrongInputPer1MUSD,
		StrongOutputPer1MUSD: defaultStrongOutputPer1M,
		ImagePerUnitUSD:      defaultImagePerUnitUSD,
	}
}

// PricingTable maps model names to USD pricing rates with configurable overrides.
type PricingTable struct {
	FastDefault   ModelRate
	StrongDefault ModelRate
	ImageDefault  float64
	Defaults      map[string]ModelRate
	Overrides     map[string]ModelRate
	Explicit      *PricingConfig
}

var defaultKnownModels = map[string]ModelRate{
	// AppKitchen primary models
	"gpt-6.1-terra": {InputPer1MUSD: defaultFastInputPer1MUSD, OutputPer1MUSD: defaultFastOutputPer1MUSD},
	"gpt-6.2-sol":   {InputPer1MUSD: defaultStrongInputPer1MUSD, OutputPer1MUSD: defaultStrongOutputPer1M},

	// Image generation models
	"gpt-image-2.6-flare":    {ImagePerUnitUSD: defaultImagePerUnitUSD},
	"gpt-image-2.6-sunburst": {ImagePerUnitUSD: defaultImagePerUnitUSD},
	"gpt-image-1.5":          {ImagePerUnitUSD: defaultImagePerUnitUSD},
	"gpt-image-1":            {ImagePerUnitUSD: defaultImagePerUnitUSD},
	"gpt-image-":             {ImagePerUnitUSD: defaultImagePerUnitUSD},
	"dall-e-3":               {ImagePerUnitUSD: 0.04},

	// Common OpenAI model families
	"gpt-4o-mini":  {InputPer1MUSD: 0.15, OutputPer1MUSD: 0.60},
	"gpt-4o":       {InputPer1MUSD: 2.50, OutputPer1MUSD: 10.00},
	"gpt-4.1-nano": {InputPer1MUSD: 0.10, OutputPer1MUSD: 0.40},
	"gpt-4.1-mini": {InputPer1MUSD: 0.40, OutputPer1MUSD: 1.60},
	"gpt-4.1":      {InputPer1MUSD: 2.00, OutputPer1MUSD: 8.00},
	"gpt-5-nano":   {InputPer1MUSD: 0.10, OutputPer1MUSD: 0.40},
	"gpt-5-mini":   {InputPer1MUSD: 0.40, OutputPer1MUSD: 1.60},
	"gpt-5":        {InputPer1MUSD: 2.50, OutputPer1MUSD: 10.00},
	"o4-mini":      {InputPer1MUSD: 1.10, OutputPer1MUSD: 4.40},
	"o3-mini":      {InputPer1MUSD: 1.10, OutputPer1MUSD: 4.40},
	"o3":           {InputPer1MUSD: 2.00, OutputPer1MUSD: 8.00},

	// Common Claude model families
	"claude-3-5-haiku":  {InputPer1MUSD: 0.80, OutputPer1MUSD: 4.00},
	"claude-haiku":      {InputPer1MUSD: 0.80, OutputPer1MUSD: 4.00},
	"claude-3-5-sonnet": {InputPer1MUSD: 3.00, OutputPer1MUSD: 15.00},
	"claude-3-7-sonnet": {InputPer1MUSD: 3.00, OutputPer1MUSD: 15.00},
	"claude-sonnet":     {InputPer1MUSD: 3.00, OutputPer1MUSD: 15.00},
	"claude-opus":       {InputPer1MUSD: 15.00, OutputPer1MUSD: 75.00},

	// Common Gemini model families
	"gemini-2.0-flash": {InputPer1MUSD: 0.10, OutputPer1MUSD: 0.40},
	"gemini-2.5-flash": {InputPer1MUSD: 0.15, OutputPer1MUSD: 0.60},
	"gemini-2.5-pro":   {InputPer1MUSD: 1.25, OutputPer1MUSD: 10.00},
	"gemini-1.5-flash": {InputPer1MUSD: 0.075, OutputPer1MUSD: 0.30},
	"gemini-1.5-pro":   {InputPer1MUSD: 1.25, OutputPer1MUSD: 5.00},
}

// DefaultPricingTable returns a new PricingTable populated with AppKitchen default rates.
func DefaultPricingTable() *PricingTable {
	defaults := make(map[string]ModelRate, len(defaultKnownModels))
	for k, v := range defaultKnownModels {
		defaults[k] = v
	}
	return &PricingTable{
		FastDefault:   ModelRate{InputPer1MUSD: defaultFastInputPer1MUSD, OutputPer1MUSD: defaultFastOutputPer1MUSD},
		StrongDefault: ModelRate{InputPer1MUSD: defaultStrongInputPer1MUSD, OutputPer1MUSD: defaultStrongOutputPer1M},
		ImageDefault:  defaultImagePerUnitUSD,
		Defaults:      defaults,
		Overrides:     make(map[string]ModelRate),
	}
}

func lookupRate(table map[string]ModelRate, normalized string) (ModelRate, bool) {
	if len(table) == 0 || normalized == "" {
		return ModelRate{}, false
	}
	// Exact case-insensitive match first.
	for k, rate := range table {
		if strings.ToLower(strings.TrimSpace(k)) == normalized {
			return rate, true
		}
	}
	// Longest prefix match (e.g. "gpt-4o-mini-2024-07-18" matches "gpt-4o-mini" before "gpt-4o").
	var best ModelRate
	bestLen := 0
	for k, rate := range table {
		prefix := strings.ToLower(strings.TrimSpace(k))
		if prefix == "" || len(prefix) <= bestLen {
			continue
		}
		if strings.HasPrefix(normalized, prefix) {
			best = rate
			bestLen = len(prefix)
		}
	}
	if bestLen > 0 {
		return best, true
	}
	return ModelRate{}, false
}

// RateFor resolves the ModelRate for a given model name, checking Overrides before built-in
// defaults and falling back to FastDefault/StrongDefault.
func (p *PricingTable) RateFor(model string, isFast bool) ModelRate {
	if p == nil {
		p = DefaultPricingTable()
	}
	norm := strings.ToLower(strings.TrimSpace(model))
	if rate, ok := lookupRate(p.Overrides, norm); ok {
		return rate
	}
	if rate, ok := lookupRate(p.Defaults, norm); ok {
		return rate
	}
	if len(p.Defaults) == 0 {
		if rate, ok := lookupRate(defaultKnownModels, norm); ok {
			return rate
		}
	}
	if isFast {
		if p.FastDefault.InputPer1MUSD > 0 || p.FastDefault.OutputPer1MUSD > 0 || p.FastDefault.ImagePerUnitUSD > 0 {
			return p.FastDefault
		}
		return ModelRate{InputPer1MUSD: defaultFastInputPer1MUSD, OutputPer1MUSD: defaultFastOutputPer1MUSD}
	}
	if p.StrongDefault.InputPer1MUSD > 0 || p.StrongDefault.OutputPer1MUSD > 0 || p.StrongDefault.ImagePerUnitUSD > 0 {
		return p.StrongDefault
	}
	return ModelRate{InputPer1MUSD: defaultStrongInputPer1MUSD, OutputPer1MUSD: defaultStrongOutputPer1M}
}

// BuildPricingTable builds a PricingTable applying explicit admin PricingConfig to the active models
// and defaults, overriding built-in model rates so hot-configured pricing takes immediate effect.
func BuildPricingTable(models Models, imageModel string, cfg PricingConfig) *PricingTable {
	pt := DefaultPricingTable()
	cfgCopy := cfg
	pt.Explicit = &cfgCopy
	pt.FastDefault = ModelRate{
		InputPer1MUSD:  cfg.FastInputPer1MUSD,
		OutputPer1MUSD: cfg.FastOutputPer1MUSD,
	}
	pt.StrongDefault = ModelRate{
		InputPer1MUSD:  cfg.StrongInputPer1MUSD,
		OutputPer1MUSD: cfg.StrongOutputPer1MUSD,
	}
	pt.ImageDefault = cfg.ImagePerUnitUSD

	fastKey := strings.ToLower(strings.TrimSpace(models.Fast))
	strongKey := strings.ToLower(strings.TrimSpace(models.Strong))
	if fastKey != "" && fastKey != strongKey {
		pt.Overrides[fastKey] = pt.FastDefault
	}
	if strongKey != "" {
		pt.Overrides[strongKey] = pt.StrongDefault
	}
	imgKey := strings.ToLower(strings.TrimSpace(imageModel))
	if imgKey != "" && imgKey != "off" && imgKey != "none" && imgKey != "disabled" {
		rate := pt.Overrides[imgKey]
		rate.ImagePerUnitUSD = cfg.ImagePerUnitUSD
		pt.Overrides[imgKey] = rate
		if imgKey == strings.ToLower(DefaultImageModel) {
			fbKey := strings.ToLower(FallbackImageModel)
			fbRate := pt.Overrides[fbKey]
			fbRate.ImagePerUnitUSD = cfg.ImagePerUnitUSD
			pt.Overrides[fbKey] = fbRate
		}
	}
	return pt
}

// EffectivePricingConfig returns the effective 5-field pricing config for display and editing.
func (p *PricingTable) EffectivePricingConfig(models Models, imageModel string) PricingConfig {
	if p == nil {
		p = DefaultPricingTable()
	}
	if p.Explicit != nil {
		return *p.Explicit
	}
	fastRate := p.RateFor(models.Fast, true)
	strongRate := p.RateFor(models.Strong, false)
	imgRate := p.ImageDefault
	if imgRate <= 0 {
		imgRate = defaultImagePerUnitUSD
	}
	imgKey := strings.ToLower(strings.TrimSpace(imageModel))
	if imgKey != "" && imgKey != "off" && imgKey != "none" && imgKey != "disabled" {
		if r := p.RateFor(imageModel, false); r.ImagePerUnitUSD > 0 {
			imgRate = r.ImagePerUnitUSD
		}
	}
	return PricingConfig{
		FastInputPer1MUSD:    fastRate.InputPer1MUSD,
		FastOutputPer1MUSD:   fastRate.OutputPer1MUSD,
		StrongInputPer1MUSD:  strongRate.InputPer1MUSD,
		StrongOutputPer1MUSD: strongRate.OutputPer1MUSD,
		ImagePerUnitUSD:      imgRate,
	}
}

// CalcUSDMicros computes the USD microdollar cost (1 USD = 1,000,000 micros) for the given usage.
func (p *PricingTable) CalcUSDMicros(model string, isFast bool, promptTokens, completionTokens, images int) int64 {
	if p == nil {
		p = DefaultPricingTable()
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	if images < 0 {
		images = 0
	}
	if promptTokens == 0 && completionTokens == 0 && images == 0 {
		return 0
	}
	rate := p.RateFor(model, isFast)
	// Since 1 USD = 1,000,000 micros, tokens * (USD / 1,000,000 tokens) * 1,000,000 = tokens * USDPer1M.
	total := float64(promptTokens)*rate.InputPer1MUSD + float64(completionTokens)*rate.OutputPer1MUSD
	if images > 0 {
		imgRate := rate.ImagePerUnitUSD
		if imgRate <= 0 {
			if p.Explicit != nil {
				imgRate = p.Explicit.ImagePerUnitUSD
			} else {
				imgRate = p.ImageDefault
				if imgRate <= 0 {
					imgRate = defaultImagePerUnitUSD
				}
			}
		}
		total += float64(images) * imgRate * 1_000_000
	}
	if total <= 0 {
		return 0
	}
	micros := int64(math.Round(total))
	if micros == 0 {
		return 1
	}
	return micros
}

// CreditsForUSDMicros rounds USD microdollars up to whole credits (1 credit = $0.01 USD).
func CreditsForUSDMicros(micros int64) int {
	if micros <= 0 {
		return 0
	}
	return int((micros + USDMicrosPerCredit - 1) / USDMicrosPerCredit)
}
