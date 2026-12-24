package desktophubs

import (
	"encoding/json"
	"fmt"
	"testing"
)

const home, a, b = "https://local.test:8443", "https://one.test", "https://two.test"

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
