package jsontypes

import (
	"encoding/json/v2"
	"testing"
)

func TestNormalizePeer(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "cn mobile local", input: "13800138000", want: "+8613800138000"},
		{name: "cn mobile spaced", input: "+86 138 0013 8000", want: "+8613800138000"},
		{name: "china mobile shortcode", input: "10086", want: "10086"},
		{name: "bank shortcode", input: "95588", want: "95588"},
		{name: "service number 1069", input: "1069012345678", want: "1069012345678"},
		{name: "alphanumeric sender", input: "  Google  ", want: "Google"},
		{name: "empty", input: "   ", wantErr: true},
		{name: "control char", input: "10086\n", wantErr: false, want: "10086"},
		{name: "embedded control char", input: "100\x0086", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizePeer(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizePeer(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestValidateDialPeer(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "138-0013-8000", want: "+8613800138000"},
		{input: "10086", want: "10086"},
		{input: "106901234567", want: "106901234567"},
		{input: "+8613800138000", want: "+8613800138000"},
		{input: "Google", wantErr: true},
		{input: "+++", wantErr: true},
		{input: "100+86", wantErr: true},
		{input: "", wantErr: true},
	}

	for _, tc := range tests {
		got, err := ValidateDialPeer(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q, got %q", tc.input, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateDialPeer(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestPhoneNumberJSON(t *testing.T) {
	var p PhoneNumber
	if err := json.Unmarshal([]byte(`"13800138000"`), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p != "+8613800138000" {
		t.Fatalf("got %q, want +8613800138000", p)
	}
	out, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(out) != `"+8613800138000"` {
		t.Fatalf("got %s", out)
	}
}
