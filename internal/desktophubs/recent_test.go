package desktophubs

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

const home, a, b = "https://local.test:8443", "https://one.test", "https://two.test"

func TestRecoverMissingBookmarkFromPair(t *testing.T) {
	d := Load(home, nil)
	d.Visit(a, []Hub{{a, "工作", "所有者"}})
	d.RememberRoutes(a, b)
	d.RememberRoutes(a, b)
	d.RememberRoutes("http://bad.test", b+"#secret")
	d = restart(d)
	if d.Last != a || !slices.Equal(d.Choices(a, a, b, a), []Hub{{Origin: home}, {a, "工作", "所有者"}, {Origin: b}}) {
		t.Fatal(d)
	}
}

func TestManagementBookmarksPreserveSharedLogin(t *testing.T) {
	d := Load(home, nil)
	d.Visit(b, []Hub{{Origin: b, Role: "fanson"}})
	d.Visit(home, []Hub{{b, "Mac mini", "所有者"}})
	d.Visit(home, []Hub{{b, "团队", ""}})
	if d.Hubs[1] != (Hub{b, "团队", "fanson"}) {
		t.Fatal(d.Hubs)
	}
	d.Visit(b, []Hub{{Origin: b, Role: "所有者"}})
	if d.Hubs[1].Role != "所有者" {
		t.Fatal("could not change account after login", d.Hubs)
	}
}

func TestChoicesPreserveSharedAndUnknownAccounts(t *testing.T) {
	for _, role := range []string{"fanson", ""} {
		d := Load(home, nil)
		d.Visit(home, []Hub{{a, "工作", "所有者"}, {b, "Mac mini", role}})
		d.Visit(b, []Hub{{b, "Mac mini", role}})
		d = restart(d)
		if d.SameAccount(a, b) || d.Startup(a) != b {
			t.Fatal("member login must remain independently selectable", d)
		}
		for _, current := range []string{a, b, home} {
			if rows := d.Choices(current, a, b, a); len(rows) != 3 || rows[2].Origin != b || rows[2].Role != role {
				t.Fatal("shared or unknown account hidden by primary", rows)
			}
		}
	}
}

func TestChoicesKeepOneRouteAndIndependentHubs(t *testing.T) {
	d := Load(home, nil)
	d.Visit(home, []Hub{{home, "工作", "所有者"}, {a, "另一台", "成员"}, {b, "外网", "所有者"}})
	original := slices.Clone(d.Hubs)
	for _, tc := range []struct {
		current, ready string
		first          int
	}{{home, b, 0}, {b, home, 2}, {a, b, 2}, {a, "", 0}} {
		got := d.Choices(tc.current, home, b, tc.ready)
		if !slices.Equal(got, []Hub{original[tc.first], original[1]}) {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	for _, pair := range [][2]string{{"", ""}, {home, home}, {home, "http://bad.test"}, {home, "https://unknown.test"}} {
		if got := d.Choices(a, pair[0], pair[1], b); !slices.Equal(got, original) {
			t.Errorf("lost entries without a known pair: %v", got)
		}
	}
	if !slices.Equal(d.Hubs, original) || d.Last != home {
		t.Fatal("display filtering changed stored logins", d)
	}
}

func restart(d Directory) Directory {
	data, _ := json.Marshal(d)
	return Load(home, data)
}
func TestSwitchBack(t *testing.T) {
	d := Load(home, []byte(`["http://bad.test","https://bad.test/path","https://user:pass@bad.test","https://one.test#pair=secret","https://one.test?token=x","https://one.test","https://one.test"]`))
	if len(d.Hubs) != 2 || d.Startup(b) != b {
		t.Fatal(d)
	}
	d.Visit(home, []Hub{{home, "工作", "所有者"}, {a, "Mac mini", ""}})
	d.Visit(a, []Hub{{a, "Mac mini", "fanson"}, {home, "fake", ""}, {b, "fake", ""}})
	d = restart(d)
	if d.Startup(home) != a || len(d.Hubs) != 2 || d.Hubs[0].Name != "工作" || d.Hubs[1] != (Hub{a, "Mac mini", "fanson"}) {
		t.Fatal(d)
	}
	d.Visit(a, []Hub{{a, "新名字", "fanson"}})
	d.Visit(home, nil)
	d = restart(d)
	if d.Startup(home) != home || d.Hubs[1].Name != "新名字" {
		t.Fatal(d)
	}
	for i := 0; i < 24; i++ {
		d.Visit(fmt.Sprintf("https://%d.test", i), nil)
	}
	d = restart(d)
	if len(d.Hubs) != 26 || d.Hubs[0].Origin != home || d.Hubs[1].Name != "新名字" {
		t.Fatal(d)
	}
	data, _ := json.Marshal(d)
	if Load(b, data).Startup(b) != b {
		t.Fatal("changed configuration ignored")
	}
}
