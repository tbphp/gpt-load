package grok

import (
	"context"

	cpaembedded "github.com/router-for-me/CLIProxyAPI/v8/gptload-embedded/embedded"
)

// grokAPIOptions 只为凭据准备完成后的业务调用设置代理目标。
func grokAPIOptions(ctx context.Context, apiRoot string) (cpaembedded.GrokOptions, error) {
	options, err := grokOptions(ctx)
	if err != nil {
		return cpaembedded.GrokOptions{}, err
	}
	endpoints, err := cpaembedded.ResolveGrokAPIEndpoints(apiRoot)
	if err != nil {
		return cpaembedded.GrokOptions{}, err
	}
	options.ModelsURL = endpoints.ModelsURL
	options.BillingWeeklyURL = endpoints.BillingWeeklyURL
	options.BillingMonthlyURL = endpoints.BillingMonthlyURL
	return options, nil
}

// MediaBase resolves the same trusted API root as chat, including the v1 prefix.
func MediaBase(root string) (string, error) {
	endpoints, err := cpaembedded.ResolveGrokAPIEndpoints(root)
	return endpoints.ExecutionBase, err
}

const MediaClientVersion = cpaembedded.GrokClientVersion
