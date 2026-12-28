//go:build mobile_owner

package main

import _ "embed"

//go:embed android-helper/owner.apk
var ownerAPK []byte
