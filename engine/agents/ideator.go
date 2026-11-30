package agents

import (
	"fmt"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/design"
)

const maxConceptNameRunes = 24

// PlanConceptDraft mirrors engine.PlanConcept for LLM JSON decoding where image_prompt
// is accepted from the model while remaining omitted from client-facing PlanConcept JSON.
type PlanConceptDraft struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	StyleDirection string            `json:"style_direction"`
	Theme          *engine.ThemeSpec `json:"theme"`
	ImagePrompt    string            `json:"image_prompt"`
}

type IdeatorResult struct {
	Concepts []PlanConceptDraft `json:"concepts"`
}

var conceptOrder = map[string]int{"c1": 0, "c2": 1, "c3": 2}

// presetColorFamily groups visually near-twin presets so the 3 concept cards always
// offer genuinely distinct visual hues instead of two near-identical warm-red or blue cards.
var presetColorFamily = map[string]string{
	design.Coral:     "红赭暖色系",
	design.Editorial: "红赭暖色系",
	design.Rose:      "红赭暖色系",
	design.Ocean:     "蓝色冷色系",
	design.Graphite:  "蓝色冷色系",
	design.Ledger:    "青绿商务系",
	design.Grove:     "森林自然绿",
	design.Espresso:  "暖棕大地系",
	design.Citrus:    "明黄琥珀系",
	design.Plum:      "梅紫创意系",
}

// diversifiedPresetOrder defines deterministic, visually distinct fallback presets
// spanning different color families when the LLM picks duplicate or near-twin palettes.
var diversifiedPresetOrder = []string{
	design.Ocean,
	design.Grove,
	design.Editorial,
	design.Plum,
	design.Citrus,
	design.Ledger,
	design.Espresso,
	design.Coral,
	design.Graphite,
	design.Rose,
}

// DiversifyConceptThemes ensures c1, c2, and c3 span 3 distinct presets and 3 distinct
// color families without rejecting the LLM output or spending extra retry budget.
// c1's anchored preset is always preserved; colliding c2/c3 presets are swapped deterministically.
func DiversifyConceptThemes(concepts []engine.PlanConcept) {
	usedPresets := make(map[string]bool, len(concepts))
	usedFamilies := make(map[string]bool, len(concepts))
	for i := range concepts {
		if concepts[i].Theme == nil {
			continue
		}
		preset := strings.TrimSpace(concepts[i].Theme.Preset)
		fam := presetColorFamily[preset]
		if i > 0 && (usedPresets[preset] || (fam != "" && usedFamilies[fam])) {
			for _, candidate := range diversifiedPresetOrder {
				candFam := presetColorFamily[candidate]
				if usedPresets[candidate] || (candFam != "" && usedFamilies[candFam]) {
					continue
				}
				concepts[i].Theme.Preset = candidate
				preset = candidate
				fam = candFam
				break
			}
		}
		usedPresets[preset] = true
		if fam != "" {
			usedFamilies[fam] = true
		}
	}
}

// PlanConcepts converts decoded drafts into engine.PlanConcept values ordered c1, c2, c3.
func (r IdeatorResult) PlanConcepts() []engine.PlanConcept {
	out := make([]engine.PlanConcept, len(r.Concepts))
	ordered := make([]engine.PlanConcept, 3)
	canOrder := len(r.Concepts) == 3
	seen := [3]bool{}
	for i, c := range r.Concepts {
		var theme *engine.ThemeSpec
		if c.Theme != nil {
			t := *c.Theme
			theme = &t
		}
		pc := engine.PlanConcept{
			ID:             strings.TrimSpace(c.ID),
			Name:           strings.TrimSpace(c.Name),
			StyleDirection: strings.TrimSpace(c.StyleDirection),
			Theme:          theme,
			ImagePrompt:    strings.TrimSpace(c.ImagePrompt),
		}
		out[i] = pc
		if canOrder {
			if slot, ok := conceptOrder[pc.ID]; ok && !seen[slot] {
				ordered[slot] = pc
				seen[slot] = true
			} else {
				canOrder = false
			}
		}
	}
	if canOrder {
		DiversifyConceptThemes(ordered)
		return ordered
	}
	return out
}

// ValidateIdeatorResult validates the raw LLM output for plan concepts.
func ValidateIdeatorResult(res IdeatorResult) error {
	return ValidatePlanConcepts(res.PlanConcepts())
}

// ValidatePlanConcepts validates the 3 visual concept directions (c1, c2, c3).
// Palette family collisions are repaired deterministically in DiversifyConceptThemes
// rather than triggering an expensive LLM retry inside the 25s ideation budget.
func ValidatePlanConcepts(concepts []engine.PlanConcept) error {
	if len(concepts) != 3 {
		return fmt.Errorf("concepts 必须恰好包含 3 个方案")
	}
	seen := map[string]bool{}
	for _, c := range concepts {
		id := strings.TrimSpace(c.ID)
		if _, ok := conceptOrder[id]; !ok || seen[id] {
			return fmt.Errorf("concept id 必须且仅包含 c1、c2、c3，收到 %q", c.ID)
		}
		seen[id] = true
		if !inRange(c.Name, maxConceptNameRunes) {
			return fmt.Errorf("concept %s 的 name 必须为 1 到 %d 字", id, maxConceptNameRunes)
		}
		if strings.TrimSpace(c.StyleDirection) == "" {
			return fmt.Errorf("concept %s 缺少 style_direction", id)
		}
		if strings.TrimSpace(c.ImagePrompt) == "" {
			return fmt.Errorf("concept %s 缺少 image_prompt", id)
		}
		if c.Theme == nil || strings.TrimSpace(c.Theme.Preset) == "" {
			return fmt.Errorf("concept %s 缺少有效的 theme.preset", id)
		}
		if err := design.ValidateTheme(c.Theme); err != nil {
			return fmt.Errorf("concept %s 主题不合法: %w", id, err)
		}
	}
	return nil
}

// IdeatorSchema returns the JSON Schema enforced on the Ideator LLM output.
func IdeatorSchema() schema {
	themeSchema := object([]string{"preset"}, schema{
		"preset":  schema{"enum": design.Presets()},
		"radius":  schema{"enum": design.Radii},
		"font":    schema{"enum": design.Fonts},
		"density": schema{"enum": design.Densities},
	})
	conceptSchema := object([]string{"id", "name", "style_direction", "theme", "image_prompt"}, schema{
		"id":              schema{"enum": []string{"c1", "c2", "c3"}},
		"name":            schema{"type": "string", "minLength": 1, "maxLength": maxConceptNameRunes},
		"style_direction": nonempty,
		"theme":           themeSchema,
		"image_prompt":    nonempty,
	})
	return object([]string{"concepts"}, schema{
		"concepts": array(conceptSchema, 3, 3),
	})
}

// IdeatorPrompt returns the universal system prompt for visual concept ideation.
func IdeatorPrompt() Prompt {
	return Prompt{
		Version: "ideator@v1",
		Text: `你是通用应用视觉艺术指导（Visual Concept Ideator）。只返回完整 JSON 对象 {"concepts":[...]}，禁止任何额外说明或 Markdown 围栏。
任务：根据给定的应用规格（app_name、summary、features、data、ui、theme）与用户原始需求，为这个应用构思恰好 3 套真正有区分度的视觉风格方向（id 依次为 c1、c2、c3）。
本能力面向全部应用品类——包括但不限于 SaaS 后台、CRM、数据仪表盘、零售/餐饮收银 POS、个人作品集、内容阅读/笔记、效率工具、生活记录与互动应用——严禁套用任何单一品类模板。

## 方案分工（必须严格遵守）
1. **c1（锚定规划方案）**：忠实承接规划师已选的 spec.theme（保留其 preset，若为空则从色板中挑选最贴合领域的一项）与 spec.ui.style，将其具象化为 2–3 句清晰可执行的中文 style_direction 与对应英文 image_prompt。
2. **c2 与 c3（两套真实反差美学）**：针对**同一个应用**提出两种截然不同的视觉气质与交互氛围，分别从下方色板中选择与 c1 不同且**色系明显拉开差距**的 preset（严禁重复 preset；严禁将相近暖红系 coral/editorial/rose 任选其二同场出现，也严禁将相近蓝系 ocean/graphite 同场出现；确保 3 套方案分属 3 个不同色系，例如冷蓝/青绿 + 暖红/大地/明黄 + 森林绿/梅紫），并在表面质感、圆角（radius）、字体气质（font）或信息密度（density）上形成鲜明对比。
3. **只改视觉、不改业务**：严禁增删或改动应用的核心功能、业务对象或数据集合；三套方案只是同一产品的不同美学呈现。

## 字段要求
- id：依次为 "c1"、"c2"、"c3"。
- name：简洁有力的中文风格标题，不超过 24 字（如「暖棕手作 · 门店柜台」「清冽专业 · 效率工作台」「墨赭刊物 · 叙事画廊」）。
- style_direction：2–3 句中文视觉与排版指导（写清版面节奏、卡片与留白质感、色彩层次、字形氛围与关键控件风格），若用户选中该方案，将直接作为 spec.ui.style 交给工程师编码。
- theme：{"preset": 预设名, "radius": "sm"|"md"|"lg", "font": "sans"|"serif-display", "density": "cozy"|"compact"}。preset 必填且只能取自下表：
` + design.Catalog() + `
- image_prompt：2–4 句英文视觉概念图提示词，描绘贴合该应用真实业务领域的**核心主界面（focused primary app screen）**，体现所选色板、卡片层次、信息密度与氛围，并明确要求：App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text (avoid garbled Chinese text), generous whitespace, high-craft modern visual design.

示例：{"concepts":[{"id":"c1","name":"石板青 · 清晰业务台","style_direction":"采用浅灰蓝底面配纯白内容卡片，顶部保留简明指标与高频操作入口。表格与状态徽标用石板青主色区分重点，层次克制而专业，兼顾长时间高频录入的舒适度。","theme":{"preset":"ledger","radius":"md","font":"sans","density":"cozy"},"image_prompt":"Focused primary app screen of a modern client management dashboard in cool slate-teal and crisp white surfaces, featuring clean summary metric cards, a structured pipeline board, and refined iconography. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text (avoid garbled Chinese text), generous whitespace, high-craft modern visual design."},{"id":"c2","name":"石墨钴蓝 · 紧凑极速","style_direction":"高对比中性灰与钴蓝强调色结合，收紧行距与控件圆角，突出数据扫描效率。侧栏与主工作区以细边框俐落分隔，呈现开发工具般的干脆与精准感。","theme":{"preset":"graphite","radius":"sm","font":"sans","density":"compact"},"image_prompt":"Focused primary app screen of a high-density productivity workspace in crisp monochrome graphite with cobalt blue accents, sharp subtle borders, compact data rows, and sleek status indicators. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text (avoid garbled Chinese text), generous whitespace, high-craft modern visual design."},{"id":"c3","name":"墨赭暖纸 · 刊物叙事","style_direction":"暖米纸底色搭配衬线标题与克制赭红点缀，弱化冰冷工具感，让客户档案与关键动态像精品商业简报一样从容展开。大圆角卡片与充裕留白带来柔和优雅的阅读节奏。","theme":{"preset":"editorial","radius":"lg","font":"serif-display","density":"cozy"},"image_prompt":"Focused primary app screen of an editorial-styled client workspace on warm ivory paper tones with terracotta accents, generous rounded cards, soft elevation, and refined serif headline cadence. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text (avoid garbled Chinese text), generous whitespace, high-craft modern visual design."}]}`,
	}
}
