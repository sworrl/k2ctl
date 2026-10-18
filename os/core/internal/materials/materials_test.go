package materials

import "testing"

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"PLA": "PLA", "Hyper PLA": "PLA", "eSUN PLA+": "PLA", "PLA Matte": "PLA", "PLA-CF": "PLA-CF", "PLA_CF": "PLA-CF",
		"PETG": "PETG", "PETG-CF": "PET-CF", "PCTG": "PETG", "TPU": "TPU", "TPU 95A": "TPU", "AMOLEN TPU": "TPU",
		"TPE": "TPU", "Flex 85A": "TPU", "ABS": "ABS", "ASA": "ASA", "PA": "PA", "Nylon": "PA", "PA-CF": "PA-CF",
		"PAHT-CF": "PA-CF", "PC": "PC", "PVA": "PVA", "HIPS": "HIPS", "PEEK": "PEEK", "": "", "mystery": "",
	}
	for in, want := range cases {
		f, ok := Classify(in)
		got := ""
		if ok {
			got = f.Name
		}
		if got != want {
			t.Errorf("Classify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRules(t *testing.T) {
	if !Flexible("TPU 95A") || Flexible("PLA") {
		t.Fatal("flexible")
	}
	if ok, why := CFSAllowed("TPU"); ok || why == "" {
		t.Fatalf("TPU in CFS: %v %q", ok, why)
	}
	for _, name := range []string{"PLA", "PETG", "ABS", "ASA", "PA-CF", "PC", "PVA", "unknown stuff"} {
		if ok, _ := CFSAllowed(name); !ok {
			t.Errorf("%s should be allowed in the CFS", name)
		}
	}
	if TempNote("PLA", 215) != "" || TempNote("PLA", 280) == "" || TempNote("TPU", 230) != "" || TempNote("", 300) != "" {
		t.Fatalf("temp notes: %q %q", TempNote("PLA", 215), TempNote("PLA", 280))
	}
	if len(Rules()) < 10 {
		t.Fatal("table")
	}
}
