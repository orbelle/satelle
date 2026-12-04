package hosted

import "testing"

func TestNoDisplay(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		goos string
		want bool
	}{
		{"ssh connection", map[string]string{"SSH_CONNECTION": "10.0.0.1 1 10.0.0.2 22", "DISPLAY": ":0"}, "linux", true},
		{"ssh tty", map[string]string{"SSH_TTY": "/dev/pts/1", "WAYLAND_DISPLAY": "wayland-0"}, "linux", true},
		{"linux without display", map[string]string{}, "linux", true},
		{"linux with x11", map[string]string{"DISPLAY": ":0"}, "linux", false},
		{"linux with wayland", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, "linux", false},
		{"darwin local", map[string]string{}, "darwin", false},
		{"darwin over ssh", map[string]string{"SSH_TTY": "/dev/ttys001"}, "darwin", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := NoDisplay(getenv, tc.goos); got != tc.want {
				t.Errorf("NoDisplay = %v, want %v", got, tc.want)
			}
		})
	}
}
