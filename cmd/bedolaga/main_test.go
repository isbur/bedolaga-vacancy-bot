package main

import "testing"

func TestParseLoginFlags(t *testing.T) {
	phone, err := parseLoginFlags([]string{"--phone", "+79990001122"})
	if err != nil {
		t.Fatal(err)
	}
	if phone != "+79990001122" {
		t.Fatalf("phone %q", phone)
	}
	phone, err = parseLoginFlags(nil)
	if err != nil || phone != "" {
		t.Fatalf("empty %q %v", phone, err)
	}
	if _, err := parseLoginFlags([]string{"--phone"}); err == nil {
		t.Fatal("missing value")
	}
	if _, err := parseLoginFlags([]string{"extra"}); err == nil {
		t.Fatal("extra arg")
	}
}
