//go:build !production

package app

import "github.com/wailsapp/wails/v3/pkg/application"

// singleInstance lets a development build run beside the installed
// application.
func singleInstance(*services) *application.SingleInstanceOptions { return nil }
