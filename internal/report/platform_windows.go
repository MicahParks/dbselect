package report

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// osVersion is Windows' marketing major and its build: "Windows 11 26100". Windows 11 still reports 10.0, so its
// builds from 22000 on are 11.
func osVersion() string {
	v := windows.RtlGetVersion()
	major := strconv.Itoa(int(v.MajorVersion))
	if v.MajorVersion == 10 && v.BuildNumber >= 22000 {
		major = "11"
	}
	return "Windows " + major + " " + strconv.Itoa(int(v.BuildNumber))
}
