//go:build !windows

package main

func reportStartupError(message string) {}

func claimInstance() bool { return true }
