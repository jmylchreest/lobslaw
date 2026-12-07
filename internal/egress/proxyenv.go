package egress

// SubprocessProxyEnv is the environment that sends a subprocess's HTTP
// through proxyURL, or nil when there is none. Both cases are set
// because libraries differ (curl reads lower case, Python's requests
// upper), and NO_PROXY is empty so no hostname can bypass the proxy.
func SubprocessProxyEnv(proxyURL string) []string {
	if proxyURL == "" {
		return nil
	}
	return []string{
		"HTTPS_PROXY=" + proxyURL,
		"https_proxy=" + proxyURL,
		"HTTP_PROXY=" + proxyURL,
		"http_proxy=" + proxyURL,
		"NO_PROXY=",
		"no_proxy=",
	}
}
