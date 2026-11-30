package sysroot

import "testing"

func TestPickSDK(t *testing.T) {
	tests := []struct {
		name      string
		real      []string
		aliases   map[string]string
		wantReal  string
		wantName  string
		wantError bool
	}{
		{
			name:     "unversioned dir with aliases",
			real:     []string{"MacOSX.sdk"},
			aliases:  map[string]string{"MacOSX27.3.sdk": "MacOSX.sdk", "MacOSX27.sdk": "MacOSX.sdk"},
			wantReal: "MacOSX.sdk", wantName: "MacOSX27.3.sdk",
		},
		{
			name:     "versioned dir with unversioned alias",
			real:     []string{"MacOSX10.15.sdk"},
			aliases:  map[string]string{"MacOSX.sdk": "MacOSX10.15.sdk"},
			wantReal: "MacOSX10.15.sdk", wantName: "MacOSX10.15.sdk",
		},
		{
			name:     "highest of several real SDKs",
			real:     []string{"MacOSX10.9.sdk", "MacOSX10.15.sdk"},
			wantReal: "MacOSX10.15.sdk", wantName: "MacOSX10.15.sdk",
		},
		{
			name:      "no version",
			real:      []string{"MacOSX.sdk"},
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, n, err := pickSDK(tt.real, tt.aliases)
			if tt.wantError {
				if err == nil {
					t.Fatalf("got %s/%s, want error", r, n)
				}
				return
			}
			if err != nil || r != tt.wantReal || n != tt.wantName {
				t.Fatalf("got %q, %q, %v; want %q, %q", r, n, err, tt.wantReal, tt.wantName)
			}
		})
	}
}
