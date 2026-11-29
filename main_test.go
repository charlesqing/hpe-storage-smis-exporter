package main

import (
	"testing"

	"github.com/magicleo21/GoWBEM/src/gowbem"
)

func TestParseFloat(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"", 0, false},
		{"5", 5, true},
		{"3.5", 3.5, true},
		{"-1", -1, true},
		{"not-a-number", 0, false},
	}
	for _, c := range cases {
		got, ok := parseFloat(c.in)
		if ok != c.ok {
			t.Errorf("parseFloat(%q): ok=%v want %v", c.in, ok, c.ok)
			continue
		}
		if ok && got != c.want {
			t.Errorf("parseFloat(%q): got %v want %v", c.in, got, c.want)
		}
	}
}

func TestSanitizeLabelValue(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"3PAR_Array_SN12345", "3PAR_Array_SN12345"},
		{"CPG FC r6", "CPG_FC_r6"},
		{"0:0:0", "0:0:0"},
		{"a  b\tc", "a_b_c"},            // runs of whitespace collapse to single _
		{`has"quote`, "hasquote"},       // quotes stripped
		{`back\slash`, "backslash"},     // backslash stripped
		{"  trim  ", "trim"},            // leading/trailing whitespace trimmed
		{"line1\nline2", "line1_line2"}, // newline becomes _
	}
	for _, c := range cases {
		got := sanitizeLabelValue(c.in)
		if got != c.want {
			t.Errorf("sanitizeLabelValue(%q): got %q want %q", c.in, got, c.want)
		}
	}
}

func TestGenerateCandidateTag(t *testing.T) {
	t.Run("uses DeviceID first", func(t *testing.T) {
		inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
		inst.Instance.Property = []gowbem.Property{
			{Name: "DeviceID", Value: &gowbem.Value{Value: "0:0:0"}},
			{Name: "ElementName", Value: &gowbem.Value{Value: "disk"}},
		}
		got := generateCandidateTag(inst)
		if got != "0:0:0" {
			t.Errorf("got %q want %q", got, "0:0:0")
		}
	})
	t.Run("falls back through chain", func(t *testing.T) {
		inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
		inst.Instance.Property = []gowbem.Property{
			{Name: "ElementName", Value: &gowbem.Value{Value: "disk"}},
			{Name: "SerialNumber", Value: &gowbem.Value{Value: "SN123"}},
		}
		got := generateCandidateTag(inst)
		if got != "disk" {
			t.Errorf("expected ElementName, got %q", got)
		}
	})
	t.Run("returns empty when nothing is present", func(t *testing.T) {
		inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
		got := generateCandidateTag(inst)
		if got != "" {
			t.Errorf("expected empty, got %q", got)
		}
	})
	t.Run("sanitizes whitespace", func(t *testing.T) {
		inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
		inst.Instance.Property = []gowbem.Property{
			{Name: "DeviceID", Value: &gowbem.Value{Value: "a b c"}},
		}
		got := generateCandidateTag(inst)
		if got != "a_b_c" {
			t.Errorf("got %q want %q", got, "a_b_c")
		}
	})
}

func TestDeduplicateTags(t *testing.T) {
	t.Run("unique tags unchanged", func(t *testing.T) {
		got := deduplicateTags([]string{"a", "b", "c"})
		want := []string{"a", "b", "c"}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	})
	t.Run("appends suffix to duplicates", func(t *testing.T) {
		got := deduplicateTags([]string{"x", "y", "x"})
		if got[0] != "x" || got[2] != "x_1" {
			t.Fatalf("got %v want [x y x_1]", got)
		}
	})
	t.Run("empty candidates become unknown_N", func(t *testing.T) {
		got := deduplicateTags([]string{"", ""})
		if got[0] != "unknown_0" || got[1] != "unknown_1" {
			t.Fatalf("got %v want [unknown_0 unknown_1]", got)
		}
	})
	t.Run("mixed empty and duplicates", func(t *testing.T) {
		got := deduplicateTags([]string{"", "a", "a", ""})
		if got[0] != "unknown_0" || got[1] != "a" || got[2] != "a_1" || got[3] != "unknown_1" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("suffix skips already-taken values", func(t *testing.T) {
		// "x_1" is itself a tag; the duplicate of "x" must skip to "x_2".
		got := deduplicateTags([]string{"x", "x_1", "x"})
		if got[0] != "x" || got[1] != "x_1" || got[2] != "x_2" {
			t.Fatalf("got %v want [x x_1 x_2]", got)
		}
	})
}

func TestTagDeduperAcrossBatches(t *testing.T) {
	// Simulates two CIM classes (TPD_StorageSystem, CIM_StorageSystem) that
	// share the same metric prefix and report the same array. Tags emitted
	// for the second batch must not collide with the first batch's tags.
	d := newTagDeduper()
	batch1 := d.apply([]string{"array01", "array02"})
	if batch1[0] != "array01" || batch1[1] != "array02" {
		t.Fatalf("batch1 = %v", batch1)
	}
	batch2 := d.apply([]string{"array01"})
	if batch2[0] != "array01_1" {
		t.Fatalf("batch2 = %v want [array01_1]", batch2)
	}
	// Empty candidates must also stay unique across batches.
	batch3 := d.apply([]string{"", ""})
	if batch3[0] != "unknown_0" || batch3[1] != "unknown_1" {
		t.Fatalf("batch3 = %v", batch3)
	}
	batch4 := d.apply([]string{""})
	if batch4[0] != "unknown_2" {
		t.Fatalf("batch4 = %v want [unknown_2]", batch4)
	}
}

func TestGetProperty(t *testing.T) {
	inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
	inst.Instance.Property = []gowbem.Property{
		{Name: "HealthState", Value: &gowbem.Value{Value: "5"}},
	}
	inst.Instance.PropertyArray = []gowbem.PropertyArray{
		{Name: "OperationalStatus", ValueArray: &gowbem.ValueArray{Value: []gowbem.Value{{Value: "2"}, {Value: "3"}}}},
	}
	if got := getProperty(inst, "HealthState"); got != "5" {
		t.Errorf("getProperty(HealthState)=%q want 5", got)
	}
	if got := getProperty(inst, "Missing"); got != "" {
		t.Errorf("getProperty(Missing)=%q want empty", got)
	}
	if got := getProperty(inst, "OperationalStatus"); got != "2" {
		t.Errorf("getProperty(OperationalStatus)=%q want 2 (first array element)", got)
	}
	if got := getProperty(nil, "x"); got != "" {
		t.Errorf("getProperty(nil) should return empty, got %q", got)
	}
}

func TestGetPropertyArray(t *testing.T) {
	inst := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
	inst.Instance.PropertyArray = []gowbem.PropertyArray{
		{Name: "OperationalStatus", ValueArray: &gowbem.ValueArray{Value: []gowbem.Value{{Value: "2"}, {Value: "5"}, {Value: "3"}}}},
	}
	got := getPropertyArray(inst, "OperationalStatus")
	if len(got) != 3 || got[0] != "2" || got[1] != "5" || got[2] != "3" {
		t.Errorf("getPropertyArray=%v want [2 5 3]", got)
	}
	// Scalar property fallback.
	inst2 := &gowbem.ValueNamedInstance{Instance: &gowbem.Instance{}}
	inst2.Instance.Property = []gowbem.Property{
		{Name: "Foo", Value: &gowbem.Value{Value: "bar"}},
	}
	got = getPropertyArray(inst2, "Foo")
	if len(got) != 1 || got[0] != "bar" {
		t.Errorf("getPropertyArray scalar fallback=%v want [bar]", got)
	}
}

func TestPickOperationalStatus(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want float64
		ok   bool
	}{
		{"empty", nil, 0, false},
		{"single ok", []string{"2"}, 2, true},
		{"ok then degraded surfaces degraded", []string{"2", "3"}, 3, true},
		{"degraded first", []string{"3", "2"}, 3, true},
		{"all ok returns ok", []string{"2", "2"}, 2, true},
		{"non-numeric ignored", []string{"", "5"}, 5, true},
		{"all non-numeric", []string{"", "x"}, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := pickOperationalStatus(c.in)
			if ok != c.ok {
				t.Fatalf("ok=%v want %v", ok, c.ok)
			}
			if ok && got != c.want {
				t.Errorf("got %v want %v", got, c.want)
			}
		})
	}
}

func TestChooseProbeClass(t *testing.T) {
	t.Run("prefers non StoragePool", func(t *testing.T) {
		active := []classDef{
			{Namespace: "root/tpd", Class: "TPD_DynamicStoragePool", Prefix: "StoragePool"},
			{Namespace: "root/tpd", Class: "TPD_Fan", Prefix: "Fan"},
		}
		got := chooseProbeClass(active)
		if got == nil || got.Prefix != "Fan" {
			t.Fatalf("got=%v want Fan", got)
		}
	})
	t.Run("falls back to first when only StoragePool", func(t *testing.T) {
		active := []classDef{
			{Namespace: "root/tpd", Class: "TPD_DynamicStoragePool", Prefix: "StoragePool"},
		}
		got := chooseProbeClass(active)
		if got == nil || got.Prefix != "StoragePool" {
			t.Fatalf("got=%v want StoragePool", got)
		}
	})
	t.Run("nil for empty", func(t *testing.T) {
		if got := chooseProbeClass(nil); got != nil {
			t.Fatalf("got=%v want nil", got)
		}
	})
}

// TestPoolCapacityComputation sanity-checks the capacity arithmetic embedded
// in collectPoolMetrics by exercising parseFloat and the derived ratios.
func TestPoolCapacityComputation(t *testing.T) {
	total, _ := parseFloat("1099511627776") // 1 TiB
	free, _ := parseFloat("274877906944")   // 0.25 TiB
	sub, _ := parseFloat("2199023255552")   // 2 TiB subscribed

	pct := (total - free) / total * 100
	if pct < 74.99 || pct > 75.01 {
		t.Errorf("usage percent = %v want ~75", pct)
	}
	ratio := sub / total
	if ratio < 1.99 || ratio > 2.01 {
		t.Errorf("overprovision ratio = %v want ~2", ratio)
	}
}
