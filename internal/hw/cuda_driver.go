package hw

import (
	"context"
	"encoding/xml"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var cudaDriverVersionPattern = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}$`)

func fetchCUDADriverVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi", "-q", "-x").Output()
	if err != nil {
		return ""
	}
	return parseCUDADriverVersion(out)
}

func parseCUDADriverVersion(raw []byte) string {
	var report struct {
		XMLName xml.Name `xml:"nvidia_smi_log"`
		CUDAUMD string   `xml:"cuda_umd_version"`
		CUDA    string   `xml:"cuda_version"`
	}
	if err := xml.Unmarshal(raw, &report); err != nil {
		return ""
	}
	for _, field := range []string{report.CUDAUMD, report.CUDA} {
		version := strings.TrimSpace(field)
		if cudaDriverVersionPattern.MatchString(version) {
			return version
		}
	}
	return ""
}
