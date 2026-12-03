// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import "testing"

// testAccBundleUploadActive decides whether acceptance steps that need a backup
// or a restore must wait, so its reading of the bundle list is checked here
// without a platform.
func TestUnitBundleUploadActive(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"all uploads finished", `{"results":[{"id":"a","upload_status":"SUCCESS"},{"id":"b","upload_status":"FAILED"}]}`, false},
		{"one running", `{"results":[{"id":"a","upload_status":"SUCCESS"},{"id":"b","upload_status":"RUNNING"}]}`, true},
		{"one queued", `{"results":[{"id":"a","upload_status":"ACCEPTED"}]}`, true},
		{"nested under another key", `{"data":{"bundles":[{"upload_status":"RUNNING"}]}}`, true},
		{"bare list", `[{"upload_status":"RUNNING"}]`, true},
		{"no bundles", `{"results":[]}`, false},
		{"empty object", `{}`, false},
		{"not JSON", `<html>502</html>`, false},
		{"empty body", ``, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := testAccBundleUploadActive([]byte(c.body)); got != c.want {
				t.Fatalf("testAccBundleUploadActive(%s) = %t, want %t", c.body, got, c.want)
			}
		})
	}
}
