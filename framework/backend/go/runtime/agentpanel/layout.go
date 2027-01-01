package agentpanel

import (
	"fmt"
	"slices"
	"strings"
)

func Translate(label Label, locale string) string {
	lang, _, _ := strings.Cut(locale, "-")
	for _, k := range []string{locale, lang, "en"} {
		if v, ok := label[k]; ok {
			return v
		}
	}
	var first string
	for k := range label {
		if first == "" || k < first {
			first = k
		}
	}
	return label[first]
}

// CheckLayout validates a single complete layer against this manifest. Auto
// panels are checked against their generated sections by the same function.
func CheckLayout(layout Layout, digest string, panels []Panel) error {
	if err := validate("Layout", layout); err != nil {
		return err
	}
	if layout.ManifestDigest != digest {
		return issue("/manifest_digest", "stale")
	}
	byID := map[string]Panel{}
	for _, p := range panels {
		byID[p.ID] = p
	}
	if _, ok := byID[layout.DefaultPanel]; !ok && layout.DefaultPanel != "" {
		return issue("/default_panel", "default")
	}
	seen := map[string]bool{}
	for i, item := range layout.Items {
		base := fmt.Sprintf("/items/%d", i)
		if err := claim(seen, item.ID, base+"/id"); err != nil {
			return err
		}
		panel, ok := byID[item.ID]
		if !ok {
			return issue(base+"/id", "panel")
		}
		groups, binds := map[string]bool{}, map[string]bool{}
		for _, g := range panel.Sections {
			groups[g.ID] = g.Collapsible
			for _, f := range g.Fields {
				binds[f.Bind] = true
			}
		}
		for j, k := range item.HiddenFields {
			if !binds[k] {
				return issue(fmt.Sprintf("%s/hidden_fields/%d", base, j), "binding")
			}
		}
		for j, k := range item.CollapsedSections {
			if !groups[k] {
				return issue(fmt.Sprintf("%s/collapsed_sections/%d", base, j), "section")
			}
		}
	}
	return nil
}
func orderFor(p Panel, tenant, user *Layout) (order int64, title Label, disabled bool, hidden, collapsed []string) {
	order = p.Order
	title = p.Title
	for _, layout := range []*Layout{tenant, user} {
		if layout == nil {
			continue
		}
		for _, v := range layout.Items {
			if v.ID != p.ID {
				continue
			}
			order = v.Order
			if layout.Layer == "tenant" {
				disabled = v.Enabled == nil || !*v.Enabled
				hidden = v.HiddenFields
				if v.Title != nil {
					title = v.Title
				}
			} else {
				collapsed = v.CollapsedSections
			}
		}
	}
	return
}
func chooseDefault(panels []PanelView, tenant, user *Layout) string {
	if len(panels) == 0 {
		return ""
	}
	for _, layer := range []*Layout{user, tenant} {
		if layer != nil && slices.ContainsFunc(panels, func(p PanelView) bool { return p.ID == layer.DefaultPanel }) {
			return layer.DefaultPanel
		}
	}
	return panels[0].ID
}
