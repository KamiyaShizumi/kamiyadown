//go:build !kamiyadown_qa

package bilibili

func rewriteQABiliURL(rawURL string) (string, bool) {
	return rawURL, false
}
