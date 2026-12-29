//go:build linux || windows

package ggcef

func testSurface(bgra []byte, stride int) surface { return surface{bgra: bgra, stride: stride} }
