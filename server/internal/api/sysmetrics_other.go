//go:build !linux

package api

import "time"

func readPlatformSysSample(_ string) rawSysSample {
	return rawSysSample{at: time.Now()}
}
