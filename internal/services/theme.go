package services

// EventUITheme carries the resolved UI appearance ({ dark: boolean }) from the webview.
const EventUITheme = "ui:theme"

func parseThemeDark(data any) (dark bool, ok bool) {
	switch v := data.(type) {
	case bool:
		return v, true
	case map[string]any:
		b, exists := v["dark"].(bool)
		return b, exists
	case []any:
		if len(v) == 1 {
			return parseThemeDark(v[0])
		}
	}
	return false, false
}
