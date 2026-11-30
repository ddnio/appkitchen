package design

// Palette is one mode of a theme. Hover is derived from Primary unless set.
type Palette struct {
	Background, Foreground         string
	Card, CardForeground           string
	Muted, MutedForeground         string
	Primary, PrimaryForeground     string
	PrimaryHover                   string
	Secondary, SecondaryForeground string
	Border, Ring                   string
}

// Preset is a named light/dark theme with the domains it suits.
type Preset struct {
	Name, Label, Domains string
	Font                 string // Default font when the spec does not choose one.
	Light, Dark          Palette
}

// Preset names, in catalog order.
const (
	Espresso  = "espresso"
	Grove     = "grove"
	Ledger    = "ledger"
	Editorial = "editorial"
	Coral     = "coral"
	Ocean     = "ocean"
	Plum      = "plum"
	Citrus    = "citrus"
	Graphite  = "graphite"
	Rose      = "rose"
)

// DefaultPreset backs a theme whose preset is empty or unknown.
const DefaultPreset = Graphite

var presets = []Preset{
	{Name: Espresso, Label: "暖棕咖啡", Domains: "咖啡馆、烘焙、餐饮、收银 POS",
		Light: Palette{Background: "#faf6f0", Foreground: "#2a1d14", Card: "#fffdf9", CardForeground: "#2a1d14",
			Muted: "#f2ebe1", MutedForeground: "#6b5544", Primary: "#8a4b1f", PrimaryForeground: "#ffffff",
			Secondary: "#f0e4d3", SecondaryForeground: "#3d2a1c", Border: "#e6dacb", Ring: "#b4692c"},
		Dark: Palette{Background: "#17110c", Foreground: "#f6efe6", Card: "#201812", CardForeground: "#f6efe6",
			Muted: "#2a2018", MutedForeground: "#b8a693", Primary: "#e0a060", PrimaryForeground: "#1a0f06",
			Secondary: "#2e231a", SecondaryForeground: "#f6efe6", Border: "#3a2d22", Ring: "#e0a060"}},
	{Name: Grove, Label: "森林绿", Domains: "健身、健康、习惯打卡、身心健康",
		Light: Palette{Background: "#f6faf7", Foreground: "#0f2418", Card: "#ffffff", CardForeground: "#0f2418",
			Muted: "#e9f2ec", MutedForeground: "#4d6656", Primary: "#15803d", PrimaryForeground: "#ffffff",
			Secondary: "#e3f0e7", SecondaryForeground: "#14532d", Border: "#d5e6da", Ring: "#16a34a"},
		Dark: Palette{Background: "#0a130e", Foreground: "#ecf7ef", Card: "#111d16", CardForeground: "#ecf7ef",
			Muted: "#18261d", MutedForeground: "#9db8a6", Primary: "#4ade80", PrimaryForeground: "#052e16",
			Secondary: "#1b2b21", SecondaryForeground: "#ecf7ef", Border: "#22352a", Ring: "#4ade80"}},
	{Name: Ledger, Label: "石板青", Domains: "财务、记账、库存、SaaS 后台管理",
		Light: Palette{Background: "#f7f9fb", Foreground: "#0f1a24", Card: "#ffffff", CardForeground: "#0f1a24",
			Muted: "#edf1f5", MutedForeground: "#536273", Primary: "#0f766e", PrimaryForeground: "#ffffff",
			Secondary: "#e6eef2", SecondaryForeground: "#1e2f3d", Border: "#dbe3ea", Ring: "#0d9488"},
		Dark: Palette{Background: "#0b1117", Foreground: "#e8eef4", Card: "#121a22", CardForeground: "#e8eef4",
			Muted: "#18222c", MutedForeground: "#96a6b6", Primary: "#2dd4bf", PrimaryForeground: "#042f2e",
			Secondary: "#1c2731", SecondaryForeground: "#e8eef4", Border: "#24313d", Ring: "#2dd4bf"}},
	{Name: Editorial, Label: "墨与赭", Domains: "作品集、博客、杂志、个人主页", Font: "serif-display",
		Light: Palette{Background: "#fbfaf7", Foreground: "#141210", Card: "#ffffff", CardForeground: "#141210",
			Muted: "#f1eee8", MutedForeground: "#5f5a52", Primary: "#a8442a", PrimaryForeground: "#ffffff",
			Secondary: "#efe9e1", SecondaryForeground: "#26221e", Border: "#e4ded5", Ring: "#a8442a"},
		Dark: Palette{Background: "#121110", Foreground: "#f4f1ec", Card: "#1a1917", CardForeground: "#f4f1ec",
			Muted: "#23211e", MutedForeground: "#a9a39a", Primary: "#e98a6b", PrimaryForeground: "#1c0a04",
			Secondary: "#282522", SecondaryForeground: "#f4f1ec", Border: "#33302c", Ring: "#e98a6b"}},
	{Name: Coral, Label: "珊瑚橘", Domains: "活动、社交、投票、社区",
		Light: Palette{Background: "#fff8f6", Foreground: "#2b1210", Card: "#ffffff", CardForeground: "#2b1210",
			Muted: "#fcebe7", MutedForeground: "#75504a", Primary: "#c2381f", PrimaryForeground: "#ffffff",
			Secondary: "#fde5df", SecondaryForeground: "#5c1d12", Border: "#f6d9d2", Ring: "#e0533c"},
		Dark: Palette{Background: "#160c0b", Foreground: "#fdeeeb", Card: "#1f1312", CardForeground: "#fdeeeb",
			Muted: "#2a1a18", MutedForeground: "#c4a19b", Primary: "#ff8a73", PrimaryForeground: "#2a0a04",
			Secondary: "#321e1b", SecondaryForeground: "#fdeeeb", Border: "#3d2522", Ring: "#ff8a73"}},
	{Name: Ocean, Label: "海洋蓝", Domains: "旅行、预订、排班、日程",
		Light: Palette{Background: "#f5f9fd", Foreground: "#0b1b2e", Card: "#ffffff", CardForeground: "#0b1b2e",
			Muted: "#e8f1fa", MutedForeground: "#4a6078", Primary: "#0b63c5", PrimaryForeground: "#ffffff",
			Secondary: "#e1eefb", SecondaryForeground: "#0c3a6b", Border: "#d3e3f3", Ring: "#2b8be6"},
		Dark: Palette{Background: "#08111c", Foreground: "#e8f2fc", Card: "#0f1a27", CardForeground: "#e8f2fc",
			Muted: "#152333", MutedForeground: "#93aac4", Primary: "#5cb3ff", PrimaryForeground: "#04162b",
			Secondary: "#182a3d", SecondaryForeground: "#e8f2fc", Border: "#203448", Ring: "#5cb3ff"}},
	{Name: Plum, Label: "梅紫", Domains: "美业、设计工作室、创意工具",
		Light: Palette{Background: "#fbf8fc", Foreground: "#22132a", Card: "#ffffff", CardForeground: "#22132a",
			Muted: "#f3ecf6", MutedForeground: "#67546f", Primary: "#7b3a96", PrimaryForeground: "#ffffff",
			Secondary: "#f0e5f5", SecondaryForeground: "#4a1f5c", Border: "#e7dcec", Ring: "#9d4edd"},
		Dark: Palette{Background: "#130c17", Foreground: "#f6eefa", Card: "#1b1220", CardForeground: "#f6eefa",
			Muted: "#251a2b", MutedForeground: "#b6a3bf", Primary: "#d19ae8", PrimaryForeground: "#23092e",
			Secondary: "#2c1f33", SecondaryForeground: "#f6eefa", Border: "#36283e", Ring: "#d19ae8"}},
	{Name: Citrus, Label: "柑橘青柠", Domains: "教育、闪卡、学习、儿童",
		Light: Palette{Background: "#fffcf3", Foreground: "#1f1a0b", Card: "#ffffff", CardForeground: "#1f1a0b",
			Muted: "#fbf3dc", MutedForeground: "#685a30", Primary: "#f59e0b", PrimaryForeground: "#1f1300",
			Secondary: "#e3f5ee", SecondaryForeground: "#134e4a", Border: "#f0e6c8", Ring: "#d97706"},
		Dark: Palette{Background: "#14110a", Foreground: "#fbf6e6", Card: "#1c1810", CardForeground: "#fbf6e6",
			Muted: "#262015", MutedForeground: "#b9ad8c", Primary: "#fbbf24", PrimaryForeground: "#1f1300",
			Secondary: "#12302c", SecondaryForeground: "#d5f5ec", Border: "#332b1c", Ring: "#fbbf24"}},
	{Name: Graphite, Label: "石墨钴蓝", Domains: "开发者工具、看板、效率工具",
		Light: Palette{Background: "#fafafa", Foreground: "#18181b", Card: "#ffffff", CardForeground: "#18181b",
			Muted: "#f4f4f5", MutedForeground: "#52525b", Primary: "#2747c9", PrimaryForeground: "#ffffff",
			Secondary: "#f0f0f2", SecondaryForeground: "#27272a", Border: "#e4e4e7", Ring: "#3b5bdb"},
		Dark: Palette{Background: "#0b0b0d", Foreground: "#f4f4f5", Card: "#141417", CardForeground: "#f4f4f5",
			Muted: "#1c1c20", MutedForeground: "#a1a1aa", Primary: "#7d97ff", PrimaryForeground: "#0a0f2c",
			Secondary: "#222227", SecondaryForeground: "#f4f4f5", Border: "#2a2a30", Ring: "#7d97ff"}},
	{Name: Rose, Label: "玫瑰酒红", Domains: "生活方式、个人日记、婚礼与纪念活动",
		Light: Palette{Background: "#fdf8f9", Foreground: "#2a1219", Card: "#ffffff", CardForeground: "#2a1219",
			Muted: "#f8eef1", MutedForeground: "#6f5059", Primary: "#9f1d47", PrimaryForeground: "#ffffff",
			Secondary: "#f8e4ea", SecondaryForeground: "#5f1030", Border: "#efdde2", Ring: "#be3a64"},
		Dark: Palette{Background: "#160b0f", Foreground: "#fbeef2", Card: "#1f1217", CardForeground: "#fbeef2",
			Muted: "#2a1a20", MutedForeground: "#c3a3ae", Primary: "#f490b0", PrimaryForeground: "#2b0614",
			Secondary: "#321e25", SecondaryForeground: "#fbeef2", Border: "#3d252e", Ring: "#f490b0"}},
}

var presetIndex = func() map[string]int {
	index := make(map[string]int, len(presets))
	for i, p := range presets {
		index[p.Name] = i
	}
	return index
}()

// Presets returns the preset names in catalog order.
func Presets() []string {
	names := make([]string, len(presets))
	for i, p := range presets {
		names[i] = p.Name
	}
	return names
}

// ValidPreset reports whether name is a catalog preset.
func ValidPreset(name string) bool {
	_, ok := presetIndex[name]
	return ok
}

// LookupPreset returns a copy of the named preset with hover colours filled in.
func LookupPreset(name string) (Preset, bool) {
	i, ok := presetIndex[name]
	if !ok {
		return Preset{}, false
	}
	p := presets[i]
	p.Light, p.Dark = withHover(p.Light), withHover(p.Dark)
	return p, true
}

func withHover(p Palette) Palette {
	if p.PrimaryHover == "" {
		p.PrimaryHover = hoverFor(mustHex(p.Primary), mustHex(p.PrimaryForeground)).Hex()
	}
	return p
}

// PresetSwatch returns a preset's light-mode primary and background, or empty strings.
func PresetSwatch(preset string) (primaryHex, bgHex string) {
	p, ok := LookupPreset(preset)
	if !ok {
		return "", ""
	}
	return p.Light.Primary, p.Light.Background
}
