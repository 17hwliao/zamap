package standalone

import "testing"

func TestValidateDataListenAddressLANGate(t *testing.T) {
	tests := []struct {
		address  string
		allowLAN bool
		valid    bool
	}{
		{"127.0.0.1:18080", false, true},
		{"127.0.0.1:18080", true, true},
		{"0.0.0.0:18080", false, false},
		{"0.0.0.0:18080", true, true},
		{"192.168.1.10:18080", false, false},
		{"192.168.1.10:18080", true, true},
		{"10.0.0.5:18080", true, true},
		{"172.16.0.5:18080", true, true},
		{"172.32.0.5:18080", true, false},
		{"8.8.8.8:18080", true, false},
		{"::1:18080", true, false},
		{"localhost:18080", false, true},
	}
	for _, test := range tests {
		err := validateDataListenAddress(test.address, test.allowLAN)
		if (err == nil) != test.valid {
			t.Fatalf("validateDataListenAddress(%q, allowLAN=%t) err = %v, want valid=%t", test.address, test.allowLAN, err, test.valid)
		}
	}
}

func TestAdminAddressAlwaysRequiresLoopback(t *testing.T) {
	for _, address := range []string{"0.0.0.0:18081", "192.168.1.10:18081", "8.8.8.8:18081"} {
		if err := validateLoopbackAddress(address); err == nil {
			t.Fatalf("admin address %q must be rejected", address)
		}
	}
}
