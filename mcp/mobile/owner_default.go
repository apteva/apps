//go:build !mobile_owner

package main

// Builds without a signed helper cannot enroll devices.
var ownerAPK []byte
