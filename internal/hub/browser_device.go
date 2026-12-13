package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const browserDeviceHints = "Sec-CH-UA-Model, Sec-CH-UA-Platform-Version, Sec-CH-UA-Full-Version-List, Sec-CH-UA-Form-Factors"

type browserDevice struct {
	Browser        string `json:"browser,omitempty"`
	BrowserVersion string `json:"browserVersion,omitempty"`
	System         string `json:"system,omitempty"`
	SystemVersion  string `json:"systemVersion,omitempty"`
	Type           string `json:"type,omitempty"`
	Family         string `json:"family,omitempty"`
	Model          string `json:"model,omitempty"`
}

func (d browserDevice) label() string {
	if d.Browser == "" || d.System == "" {
		return d.Browser + d.System
	}
	return d.Browser + " · " + d.System
}

var browserVersionPattern = regexp.MustCompile(`^[0-9]{1,6}(?:[._][0-9]{1,8}){0,3}`)
var browserBrandPattern = regexp.MustCompile(`"([^"\\]+)"\s*;\s*v="([0-9.]+)"`)

func versionAfter(agent, token string) string {
	_, value, ok := strings.Cut(agent, token)
	if !ok {
		return ""
	}
	return strings.ReplaceAll(browserVersionPattern.FindString(value), "_", ".")
}

func hintString(value string) string {
	decoded, _ := strconv.Unquote(strings.TrimSpace(value))
	return decoded
}

var browserUserAgentTokens = []struct{ name, token string }{
	{"华为浏览器", "huaweibrowser/"}, {"微信内置浏览器", "micromessenger/"},
	{"Edge", "edg/"}, {"Edge", "edga/"}, {"Edge", "edgios/"}, {"Edge", "edge/"},
	{"Samsung Internet", "samsungbrowser/"}, {"Opera", "opr/"}, {"Opera", "opios/"},
	{"Vivaldi", "vivaldi/"}, {"UC 浏览器", "ucbrowser/"}, {"Firefox", "fxios/"}, {"Firefox", "firefox/"},
	{"ArkWeb", "arkweb/"}, {"Chrome", "crios/"}, {"Chrome", "chrome/"}, {"Chromium", "chromium/"},
}

func browserFromUserAgent(ua string) (string, string) {
	for _, browser := range browserUserAgentTokens {
		if strings.Contains(ua, browser.token) {
			name := browser.name
			if name == "Chrome" && strings.Contains(ua, "; wv") {
				name = "Android WebView"
			}
			return name, strings.TrimSuffix(versionAfter(ua, browser.token), ".0.0.0")
		}
	}
	if strings.Contains(ua, "safari/") {
		return "Safari", versionAfter(ua, "version/")
	}
	return "", ""
}

func modelFromUserAgent(agent, marker string) string {
	start := strings.Index(strings.ToLower(agent), marker)
	if start < 0 {
		return ""
	}
	platform, _, _ := strings.Cut(agent[start:], ")")
	_, fields, _ := strings.Cut(platform, ";")
	for _, field := range strings.Split(fields, ";") {
		field = strings.TrimSpace(field)
		if strings.HasPrefix(strings.ToLower(field), "build/") {
			continue
		}
		if build := strings.Index(strings.ToLower(field), " build/"); build >= 0 {
			field = field[:build]
		}
		model := cleanDeviceModel(field)
		if strings.Contains(model, " ") || strings.ContainsFunc(model, unicode.IsDigit) {
			return model
		}
	}
	return ""
}

func cleanDeviceModel(value string) string {
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	case "k", "unknown", "null", "generic", "android", "iphone", "ipad", "mobile", "tablet", "desktop", "openharmony", "harmonyos":
		return ""
	}
	if len(value) > 120 || !strings.ContainsFunc(value, unicode.IsLetter) || strings.ContainsFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune(" -_+.()/", r)
	}) {
		return ""
	}
	return value
}

func detectBrowserDevice(headers http.Header) browserDevice {
	agent := headers.Get("User-Agent")
	ua := strings.ToLower(agent)
	browser, browserVersion := browserFromUserAgent(ua)
	d := browserDevice{Browser: browser, BrowserVersion: browserVersion}
	switch {
	case strings.Contains(ua, "openharmony"), strings.Contains(ua, "harmonyos"):
		d.System = "OpenHarmony"
		token := "openharmony "
		if strings.Contains(ua, "harmonyos") {
			token = "harmonyos "
		}
		if token == "harmonyos " || browser == "华为浏览器" {
			d.System = "HarmonyOS"
		}
		d.SystemVersion = versionAfter(ua, token)
		d.Model = modelFromUserAgent(agent, token)
	case strings.Contains(ua, "android"):
		d.System = "Android"
		d.Model = modelFromUserAgent(agent, "android ")
		if !strings.Contains(ua, "android 10; k)") && !strings.Contains(ua, "android 10; k;") {
			d.SystemVersion = versionAfter(ua, "android ")
		}
	case strings.Contains(ua, "iphone"):
		d.System, d.Type, d.Family = "iOS", "phone", "iPhone"
		d.SystemVersion = versionAfter(ua, "iphone os ")
	case strings.Contains(ua, "ipad"):
		d.System, d.Type, d.Family = "iPadOS", "tablet", "iPad"
		d.SystemVersion = versionAfter(ua, "cpu os ")
	case strings.Contains(ua, "windows"):
		d.System = "Windows"
	case strings.Contains(ua, "mac os x"):
		d.System = "macOS"
		if version := versionAfter(ua, "mac os x "); version != "10.15.7" {
			d.SystemVersion = version
		}
	case strings.Contains(ua, "cros "):
		d.System = "ChromeOS"
	case strings.Contains(ua, "linux"):
		d.System = "Linux"
	}
	if d.Family != "" && d.Browser == "Safari" && majorVersion(d.BrowserVersion) >= 26 {
		d.SystemVersion = "" // Safari 26 uses a compatibility OS version in the UA.
	}
	applyBrowserHints(&d, headers)
	if d.Type == "" {
		d.Type = browserDeviceType(ua, headers, d.System)
	}
	return d
}

func majorVersion(version string) int {
	major, _, _ := strings.Cut(version, ".")
	number, _ := strconv.Atoi(major)
	return number
}

func applyBrowserHints(d *browserDevice, headers http.Header) {
	brands := []struct{ hint, name string }{
		{"HuaweiBrowser", "华为浏览器"}, {"Huawei Browser", "华为浏览器"}, {"Microsoft Edge", "Edge"},
		{"Samsung Internet", "Samsung Internet"}, {"Opera", "Opera"}, {"Brave", "Brave"}, {"Vivaldi", "Vivaldi"},
		{"Android WebView", "Android WebView"}, {"ArkWeb", "ArkWeb"}, {"Google Chrome", "Chrome"}, {"Chromium", "Chromium"},
	}
	versions := make(map[string]string)
	for _, header := range []string{"Sec-CH-UA", "Sec-CH-UA-Full-Version-List"} {
		for _, entry := range browserBrandPattern.FindAllStringSubmatch(headers.Get(header), -1) {
			if browserVersionPattern.FindString(entry[2]) == entry[2] {
				versions[entry[1]] = entry[2]
			}
		}
	}
	for _, brand := range brands {
		version := versions[brand.hint]
		if version == "" || (brand.name != d.Browser && d.Browser != "" && d.Browser != "Chrome" && d.Browser != "Chromium") {
			continue
		}
		if brand.name == "Chromium" && d.Browser == "Chrome" {
			continue
		}
		if brand.name != d.Browser || strings.Contains(version, ".") || !strings.Contains(d.BrowserVersion, ".") {
			d.BrowserVersion = strings.TrimSuffix(version, ".0.0.0")
		}
		d.Browser = brand.name
		break
	}
	platforms := map[string]string{"android": "Android", "windows": "Windows", "macos": "macOS", "linux": "Linux", "chrome os": "ChromeOS",
		"harmonyos": "HarmonyOS", "openharmony": "OpenHarmony", "ios": "iOS", "ipados": "iPadOS"}
	platform := platforms[strings.ToLower(hintString(headers.Get("Sec-CH-UA-Platform")))]
	if platform != "" && (d.System == "" || d.System == "Linux") {
		d.System = platform
	}
	version := hintString(headers.Get("Sec-CH-UA-Platform-Version"))
	platformMatches := platform != "" && (platform == d.System || (platform == "OpenHarmony" && d.System == "HarmonyOS"))
	if platformMatches && version != "" && version != "0.0.0" && version != "0" && browserVersionPattern.FindString(version) == version {
		if d.System == "Windows" {
			switch major := majorVersion(version); {
			case major >= 13:
				d.SystemVersion = "11+"
			case major >= 1 && major <= 10:
				d.SystemVersion = "10"
			}
		} else {
			d.SystemVersion = version
		}
	}
	if model := cleanDeviceModel(hintString(headers.Get("Sec-CH-UA-Model"))); model != "" {
		d.Model = model
	}
}

func browserDeviceType(ua string, headers http.Header, system string) string {
	factors := strings.ToLower(headers.Get("Sec-CH-UA-Form-Factors"))
	switch {
	case strings.Contains(ua, "(tablet;"), strings.Contains(factors, `"tablet"`):
		return "tablet"
	case strings.Contains(ua, "(phone;"), strings.Contains(factors, `"mobile"`):
		return "phone"
	case strings.Contains(ua, "(pc;"):
		return "desktop"
	case headers.Get("Sec-CH-UA-Mobile") == "?1", strings.Contains(ua, " mobile"):
		return "phone"
	case strings.Contains(factors, `"desktop"`), system == "macOS", system == "Windows", system == "Linux", system == "ChromeOS":
		return "desktop"
	}
	return ""
}

func storeBrowserDevice(ctx context.Context, tx *sql.Tx, id string, now int64, device browserDevice) error {
	data, err := json.Marshal(device)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO app_session_browser_devices(session_id,device)
		SELECT id,? FROM app_sessions WHERE id=? AND (expires_at=0 OR expires_at>?)
		ON CONFLICT(session_id) DO UPDATE SET device=json_patch(
			CASE WHEN json_extract(app_session_browser_devices.device,'$.system')<>json_extract(excluded.device,'$.system')
			OR json_extract(app_session_browser_devices.device,'$.browser')<>json_extract(excluded.device,'$.browser')
			THEN '{}' ELSE app_session_browser_devices.device END, excluded.device)
		WHERE excluded.device<>'{}' AND app_session_browser_devices.device<>excluded.device`, string(data), id, now)
	return err
}
