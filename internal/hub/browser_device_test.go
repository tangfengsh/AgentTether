package hub

import (
	"net/http"
	"testing"
)

func TestDetectBrowserDevice(t *testing.T) {
	const reducedAndroid = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 Chrome/134.0.0.0 Mobile Safari/537.36"
	const harmony = "Mozilla/5.0 (Phone; OpenHarmony 6.0) AppleWebKit/537.36 Chrome/132.0.0.0 Safari/537.36 ArkWeb/6.0.0.0 Mobile HuaweiBrowser/16.1.14.301"
	for _, test := range []struct {
		name  string
		ua    string
		hints map[string]string
		want  browserDevice
	}{
		{name: "reduced Android reports no model or system version", ua: reducedAndroid,
			want: browserDevice{Browser: "Chrome", BrowserVersion: "134", System: "Android", Type: "phone"}},
		{name: "Chromium client hints supply model and versions", ua: reducedAndroid,
			hints: map[string]string{"Sec-CH-UA-Platform": `"Android"`, "Sec-CH-UA-Platform-Version": `"15.0.0"`, "Sec-CH-UA-Model": `"Pixel 9"`, "Sec-CH-UA-Mobile": "?1",
				"Sec-CH-UA-Form-Factors":      `"Desktop"`,
				"Sec-CH-UA-Full-Version-List": `"Not(A:Brand";v="99.0.0.0", "Chromium";v="134.0.6998.44", "Google Chrome";v="134.0.6998.44"`},
			want: browserDevice{Browser: "Chrome", BrowserVersion: "134.0.6998.44", System: "Android", SystemVersion: "15.0.0", Type: "phone", Model: "Pixel 9"}},
		{name: "Android UA model fallback", ua: "Mozilla/5.0 (Linux; U; Android 13; zh-CN; SM-S911B Build/TP1A.221005.002; wv) Chrome/120.0.0.0 Mobile Safari/537.36",
			want: browserDevice{Browser: "Android WebView", BrowserVersion: "120", System: "Android", SystemVersion: "13", Type: "phone", Model: "SM-S911B"}},
		{name: "Huawei browser and phone with model hint", ua: harmony,
			hints: map[string]string{"Sec-CH-UA-Platform": `"OpenHarmony"`, "Sec-CH-UA-Platform-Version": `"6.0.1"`, "Sec-CH-UA-Model": `"ALN-AL00"`,
				"Sec-CH-UA-Full-Version-List": `"ArkWeb";v="6.0.0.0", "Chromium";v="132.0.6123.45"`},
			want: browserDevice{Browser: "华为浏览器", BrowserVersion: "16.1.14.301", System: "HarmonyOS", SystemVersion: "6.0.1", Type: "phone", Model: "ALN-AL00"}},
		{name: "ArkWeb identifies tablets even with Mobile compatibility", ua: "Mozilla/5.0 (Tablet; OpenHarmony 5.0) AppleWebKit/537.36 Chrome/114.0.0.0 Safari/537.36 ArkWeb/4.1.6.1 Mobile",
			want: browserDevice{Browser: "ArkWeb", BrowserVersion: "4.1.6.1", System: "OpenHarmony", SystemVersion: "5.0", Type: "tablet"}},
		{name: "Safari 26 supplies phone family but freezes OS version", ua: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_6 like Mac OS X) AppleWebKit/605.1.15 Version/26.0 Mobile/15E148 Safari/604.1",
			want: browserDevice{Browser: "Safari", BrowserVersion: "26.0", System: "iOS", Type: "phone", Family: "iPhone"}},
		{name: "Windows Edge uses full brand version and OS hint", ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/144.0.0.0 Safari/537.36 Edg/144.0.0.0",
			hints: map[string]string{"Sec-CH-UA-Platform": `"Windows"`, "Sec-CH-UA-Platform-Version": `"19.0.0"`,
				"Sec-CH-UA-Full-Version-List": `"Chromium";v="144.0.7544.93", "Microsoft Edge";v="144.0.3719.104"`},
			want: browserDevice{Browser: "Edge", BrowserVersion: "144.0.3719.104", System: "Windows", SystemVersion: "11+", Type: "desktop"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			headers := make(http.Header)
			headers.Set("User-Agent", test.ua)
			for key, value := range test.hints {
				headers.Set(key, value)
			}
			if got := detectBrowserDevice(headers); got != test.want {
				t.Fatalf("device = %+v, want %+v", got, test.want)
			}
		})
	}
}
