package preferences

import "testing"

func TestTypedReadsFallBack(t *testing.T) {
	store := Memory{"bool": "nope", "int": "500", "low": "-4", "text": "binary", "bad": "other", "json": `["a","b"]`}
	if !Bool(store, "bool", true) || Bool(store, "missing", false) {
		t.Fatal("unreadable and missing booleans fall back")
	}
	if Int(store, "int", 4, 1, 10) != 10 || Int(store, "low", 4, 1, 10) != 1 || Int(store, "missing", 4, 1, 10) != 4 {
		t.Fatal("integers are clamped and fall back")
	}
	if Text(store, "text", "decimal", "decimal", "binary") != "binary" || Text(store, "bad", "decimal", "decimal", "binary") != "decimal" {
		t.Fatal("text outside the allowed values falls back")
	}
	list := []string{"default"}
	JSON(store, "json", &list)
	if len(list) != 2 || list[1] != "b" {
		t.Fatalf("json read %v", list)
	}
	JSON(store, "missing", &list)
	if len(list) != 2 {
		t.Fatal("a missing JSON key leaves the target")
	}
}

func TestWritesRoundTrip(t *testing.T) {
	store := Memory{}
	if err := SetBool(store, "b", true); err != nil {
		t.Fatal(err)
	}
	if err := SetInt(store, "i", 7); err != nil {
		t.Fatal(err)
	}
	if err := SetJSON(store, "j", map[string]int{"x": 1}); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]int
	JSON(store, "j", &decoded)
	if !Bool(store, "b", false) || Int(store, "i", 0, 0, 10) != 7 || decoded["x"] != 1 {
		t.Fatalf("store %v", store)
	}
}
