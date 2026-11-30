package hw

import "testing"

func TestParseCUDADriverVersion(t *testing.T) {
	for _, tc := range []struct {
		name, fields, want string
	}{
		{"legacy field", `<cuda_version> 12.8 </cuda_version>`, "12.8"},
		{"modern field", `<cuda_version>12.8</cuda_version><cuda_umd_version>13.0</cuda_umd_version>`, "13.0"},
		{"legacy fallback", `<cuda_version>12.8</cuda_version><cuda_umd_version>N/A</cuda_umd_version>`, "12.8"},
		{"unavailable", `<cuda_version>N/A</cuda_version>`, ""},
		{"per-GPU data", `<gpu><cuda_version>8.6</cuda_version></gpu>`, ""},
		{"invalid XML", `<cuda_version>12.8`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`<?xml version="1.0"?><!DOCTYPE nvidia_smi_log SYSTEM "nvsmi_device_v12.dtd"><nvidia_smi_log>` + tc.fields + `</nvidia_smi_log>`)
			if got := parseCUDADriverVersion(raw); got != tc.want {
				t.Fatalf("parseCUDADriverVersion() = %q, want %q", got, tc.want)
			}
		})
	}
}
