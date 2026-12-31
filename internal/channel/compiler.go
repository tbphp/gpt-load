package channel

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"gpt-load/internal/channel/spec"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

type compiledExtensions struct {
	paramsNormalizers    map[spec.ParamsNormalizerID]spec.ParamsNormalizer
	credentialValidators map[spec.CredentialValidatorID]spec.CredentialValidator
	routeResolvers       map[spec.RouteResolverID]spec.RouteResolver
}

func compileBuiltInModules(channelModules []spec.Module) ([]definition, error) {
	definitions := make([]definition, 0, len(channelModules))
	for _, channelModule := range channelModules {
		extensions, err := compileModuleExtensions(channelModule)
		if err != nil {
			return nil, err
		}
		compiled, err := compileModule(channelModule.Definition, extensions)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, compiled)
	}
	if err := validatePartnerSeats(definitions); err != nil {
		return nil, err
	}
	return definitions, nil
}

// 首席唯一、精选最多 3 家，与对外的合作套餐席位一致。
const (
	maxPrincipalPartners = 1
	maxFeaturedPartners  = 3
)

func validatePartnerSeats(definitions []definition) error {
	counts := make(map[PartnerTier]int)
	for _, compiled := range definitions {
		if compiled.descriptor.Partner != nil {
			counts[compiled.descriptor.Partner.Tier]++
		}
	}
	if counts[PartnerPrincipal] > maxPrincipalPartners {
		return fmt.Errorf("channel registry declares %d principal partners, at most %d allowed", counts[PartnerPrincipal], maxPrincipalPartners)
	}
	if counts[PartnerFeatured] > maxFeaturedPartners {
		return fmt.Errorf("channel registry declares %d featured partners, at most %d allowed", counts[PartnerFeatured], maxFeaturedPartners)
	}
	return nil
}

func compileModuleExtensions(channelModule spec.Module) (compiledExtensions, error) {
	result := compiledExtensions{
		paramsNormalizers:    make(map[spec.ParamsNormalizerID]spec.ParamsNormalizer),
		credentialValidators: make(map[spec.CredentialValidatorID]spec.CredentialValidator),
		routeResolvers:       make(map[spec.RouteResolverID]spec.RouteResolver),
	}
	for id, extension := range channelModule.Extensions.ParamsNormalizers {
		if id == "" || extension == nil {
			return compiledExtensions{}, fmt.Errorf("channel %q registers an invalid params normalizer", channelModule.Definition.ID)
		}
		if channelModule.Definition.ParamsNormalizer != id {
			return compiledExtensions{}, fmt.Errorf("channel %q registers unreferenced params normalizer %q", channelModule.Definition.ID, id)
		}
		result.paramsNormalizers[id] = extension
	}
	for id, extension := range channelModule.Extensions.CredentialValidators {
		if id == "" || extension == nil {
			return compiledExtensions{}, fmt.Errorf("channel %q registers an invalid credential validator", channelModule.Definition.ID)
		}
		if channelModule.Definition.CredentialValidator != id {
			return compiledExtensions{}, fmt.Errorf("channel %q registers unreferenced credential validator %q", channelModule.Definition.ID, id)
		}
		result.credentialValidators[id] = extension
	}
	referencedResolvers := make(map[spec.RouteResolverID]struct{})
	for _, route := range channelModule.Definition.Routes {
		if route.Resolver != "" {
			referencedResolvers[route.Resolver] = struct{}{}
		}
	}
	for id, extension := range channelModule.Extensions.RouteResolvers {
		if id == "" || extension == nil {
			return compiledExtensions{}, fmt.Errorf("channel %q registers an invalid route resolver", channelModule.Definition.ID)
		}
		if _, referenced := referencedResolvers[id]; !referenced {
			return compiledExtensions{}, fmt.Errorf("channel %q registers unreferenced route resolver %q", channelModule.Definition.ID, id)
		}
		result.routeResolvers[id] = extension
	}
	return result, nil
}

func compileModule(source spec.Definition, extensions compiledExtensions) (definition, error) {
	id := string(source.ID)
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" ||
		strings.HasPrefix(id, "_") || strings.HasSuffix(id, "_") {
		return definition{}, fmt.Errorf("invalid channel ID %q", id)
	}
	if strings.TrimSpace(source.Name) == "" || strings.TrimSpace(source.Mark) == "" {
		return definition{}, fmt.Errorf("channel %q has incomplete metadata", id)
	}
	notices, err := compileNotices(id, source.Notices)
	if err != nil {
		return definition{}, err
	}
	partner, err := compilePartner(id, source.Partner, source.Connection.Type)
	if err != nil {
		return definition{}, err
	}
	icon := strings.TrimSpace(source.Icon)
	if icon == "" {
		icon = id
	}
	if !source.Provider.ProviderKind.Valid() {
		return definition{}, fmt.Errorf("channel %q has invalid provider kind %q", id, source.Provider.ProviderKind)
	}
	if err := validateConnection(source); err != nil {
		return definition{}, err
	}
	params, err := compileSchema(id, "params", source.Params)
	if err != nil {
		return definition{}, err
	}
	credentials, err := compileSchema(id, "credential", source.Credentials)
	if err != nil {
		return definition{}, err
	}
	validateParams, err := resolveParamsNormalizer(id, source.ParamsNormalizer, extensions)
	if err != nil {
		return definition{}, err
	}
	validateCredential, err := resolveCredentialValidator(id, source.CredentialValidator, extensions)
	if err != nil {
		return definition{}, err
	}
	modes, resolvers, responsesStoreHandlings, publicRoutes, err := compileRoutes(
		id,
		source.Routes,
		extensions,
	)
	if err != nil {
		return definition{}, err
	}
	if err := validateTargetPolicy(source, params); err != nil {
		return definition{}, err
	}
	if source.Capabilities.ResetCreditAction != "" && source.Capabilities.QuotaObservation == "" {
		return definition{}, fmt.Errorf("channel %q binds reset credit without quota observation", id)
	}

	fixedBaseURL := ""
	var fixedTargetConfig json.RawMessage
	if source.Provider.FixedBaseURL != "" {
		fixedBaseURL, err = normalizeBaseURL(source.Provider.FixedBaseURL)
		if err != nil {
			return definition{}, fmt.Errorf("channel %q has invalid fixed base URL: %w", id, err)
		}
		fixedTargetConfig = canonicalJSON(map[string]string{"base_url": fixedBaseURL})
	}

	defaultBaseURLs := make([]string, 0, len(source.Provider.DefaultBaseURLs))
	for _, raw := range source.Provider.DefaultBaseURLs {
		value, err := spec.NormalizeHTTPSBaseURL(raw)
		if err != nil {
			return definition{}, fmt.Errorf("channel %q has invalid default URL hint: %w", id, err)
		}
		defaultBaseURLs = append(defaultBaseURLs, value)
	}
	return definition{
		responsesWebsocket: source.ResponsesWebsocket,
		descriptor: Descriptor{
			DefaultBaseURLs:  defaultBaseURLs,
			ID:               source.ID,
			Name:             source.Name,
			Mark:             source.Mark,
			Icon:             icon,
			SearchTerms:      append([]string(nil), source.SearchTerms...),
			Description:      source.Description,
			Notices:          notices,
			Partner:          partner,
			ParamFields:      params.descriptors(),
			CredentialFields: credentials.descriptors(),
			Connection: ConnectionDescriptor{
				Type:                 string(source.Connection.Type),
				CredentialInput:      source.Connection.CredentialInput,
				AuthorizationMethods: append([]AuthorizationMethod(nil), source.Connection.AuthorizationMethods...),
			},
			Capabilities: publicCapabilities(
				source.Capabilities,
				source.Routes,
				source.Provider.ProviderKind,
			),
			Routes:          publicRoutes,
			ClientProtocols: orderedProtocols(modes),
		},
		params:                  params,
		validateParams:          validateParams,
		credentials:             credentials,
		validateCredential:      validateCredential,
		catalogProviderID:       source.Provider.CatalogProviderID,
		providerKind:            source.Provider.ProviderKind,
		connection:              cloneConnection(source.Connection),
		capabilities:            cloneCapabilityBindings(source.Capabilities),
		endpointPolicy:          source.Provider.EndpointPolicy,
		fixedBaseURL:            fixedBaseURL,
		fixedTargetConfig:       fixedTargetConfig,
		modes:                   modes,
		resolvers:               resolvers,
		responsesStoreHandlings: responsesStoreHandlings,
	}, nil
}

func compileNotices(channelID string, source []spec.Notice) ([]NoticeDescriptor, error) {
	if len(source) == 0 {
		return nil, nil
	}
	result := make([]NoticeDescriptor, 0, len(source))
	seen := make(map[spec.NoticeID]struct{}, len(source))
	for _, notice := range source {
		if !notice.ID.Valid() || !notice.Tone.Valid() {
			return nil, fmt.Errorf("channel %q has invalid notice %q/%q", channelID, notice.ID, notice.Tone)
		}
		if _, duplicate := seen[notice.ID]; duplicate {
			return nil, fmt.Errorf("channel %q has duplicate notice %q", channelID, notice.ID)
		}
		seen[notice.ID] = struct{}{}
		result = append(result, NoticeDescriptor{ID: notice.ID, Tone: notice.Tone})
	}
	return result, nil
}

func compilePartner(channelID string, source spec.Partner, connectionType spec.ConnectionType) (*PartnerDescriptor, error) {
	if source == (spec.Partner{}) {
		return nil, nil
	}
	if !source.Tier.Valid() {
		return nil, fmt.Errorf("channel %q has invalid partner tier %q", channelID, source.Tier)
	}
	// 合作推荐只出现在 API 密钥渠道的选择处，订阅账号渠道不参与。
	if connectionType != spec.ConnectionAPIKey {
		return nil, fmt.Errorf("channel %q declares a partner on a non-API-key connection", channelID)
	}
	if err := validatePartnerSignupURL(source.SignupURL); err != nil {
		return nil, fmt.Errorf("channel %q has invalid partner signup URL: %w", channelID, err)
	}
	return &PartnerDescriptor{Tier: source.Tier, SignupURL: source.SignupURL}, nil
}

// 注册链接原样展示给浏览器，保留统计用的查询参数，只要求是不带凭据的 HTTPS 绝对地址。
func validatePartnerSignupURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("must be an absolute HTTPS URL without credentials")
	}
	return nil
}

func validateConnection(source spec.Definition) error {
	id := source.ID
	connection := source.Connection
	switch connection.Type {
	case spec.ConnectionAPIKey:
		if connection.CredentialInput != "batch_text" || len(connection.AuthorizationMethods) != 0 {
			return fmt.Errorf("channel %q has invalid API key connection", id)
		}
		if source.Capabilities.SubscriptionDriver != "" || source.Capabilities.ModelDiscovery != "" ||
			source.Capabilities.QuotaObservation != "" || source.Capabilities.ResetCreditAction != "" {
			return fmt.Errorf("channel %q binds subscription capabilities to an API key connection", id)
		}
	case spec.ConnectionSubscription:
		if connection.CredentialInput != "authorization" || len(connection.AuthorizationMethods) == 0 {
			return fmt.Errorf("channel %q has invalid subscription connection", id)
		}
		if source.Capabilities.SubscriptionDriver == "" {
			return fmt.Errorf("channel %q has no subscription driver", id)
		}
	default:
		return fmt.Errorf("channel %q has invalid connection type %q", id, connection.Type)
	}
	seen := make(map[spec.AuthorizationMethod]struct{}, len(connection.AuthorizationMethods))
	for _, method := range connection.AuthorizationMethods {
		if !method.Valid() {
			return fmt.Errorf("channel %q has invalid authorization method %q", id, method)
		}
		if _, duplicate := seen[method]; duplicate {
			return fmt.Errorf("channel %q has duplicate authorization method %q", id, method)
		}
		seen[method] = struct{}{}
	}
	return nil
}

func compileSchema(channelID string, name string, fields []spec.Field) (objectSchema, error) {
	result := make(objectSchema, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		if field.Key == "" || field.Normalizer == nil {
			return nil, fmt.Errorf("channel %q has invalid %s field", channelID, name)
		}
		if _, duplicate := seen[field.Key]; duplicate {
			return nil, fmt.Errorf("channel %q has duplicate %s field %q", channelID, name, field.Key)
		}
		seen[field.Key] = struct{}{}
		if field.InputKind != spec.InputText && field.InputKind != spec.InputURL && field.InputKind != spec.InputSecret {
			return nil, fmt.Errorf("channel %q has invalid %s field %q input kind", channelID, name, field.Key)
		}
		if field.Sensitive != (field.InputKind == spec.InputSecret) {
			return nil, fmt.Errorf("channel %q has inconsistent %s field %q sensitivity", channelID, name, field.Key)
		}
		if field.Sensitive && field.Default != "" {
			return nil, fmt.Errorf("channel %q has a secret default for %s field %q", channelID, name, field.Key)
		}
		defaultValue := ""
		var publicDefault *string
		if field.Default != "" {
			var err error
			defaultValue, err = field.Normalizer(field.Default)
			if err != nil {
				return nil, fmt.Errorf("channel %q has invalid default for %s field %q: %w", channelID, name, field.Key, err)
			}
			value := defaultValue
			publicDefault = &value
		}
		result = append(result, fieldSpec{
			descriptor: FieldDescriptor{
				Key: field.Key, Label: field.Label, InputKind: field.InputKind,
				Required: field.Required, Sensitive: field.Sensitive, DefaultValue: publicDefault,
			},
			defaultValue: defaultValue,
			normalize:    normalizer(field.Normalizer),
		})
	}
	return result, nil
}

func resolveParamsNormalizer(
	channelID string,
	id spec.ParamsNormalizerID,
	extensions compiledExtensions,
) (func(json.RawMessage) (map[string]string, error), error) {
	if id == "" {
		return nil, nil
	}
	normalizer, ok := extensions.paramsNormalizers[id]
	if !ok {
		return nil, fmt.Errorf("channel %q references unknown params normalizer %q", channelID, id)
	}
	return func(raw json.RawMessage) (map[string]string, error) {
		values, err := normalizer(raw)
		if err != nil {
			return nil, &ValidationError{Field: "params", Reason: err.Error()}
		}
		return values, nil
	}, nil
}

func resolveCredentialValidator(
	channelID string,
	id spec.CredentialValidatorID,
	extensions compiledExtensions,
) (func(map[string]string) error, error) {
	if id == "" {
		return nil, nil
	}
	validator, ok := extensions.credentialValidators[id]
	if !ok {
		return nil, fmt.Errorf("channel %q references unknown credential validator %q", channelID, id)
	}
	return func(values map[string]string) error {
		if err := validator(values); err != nil {
			return &ValidationError{Field: "credential", Reason: err.Error()}
		}
		return nil
	}, nil
}

func compileRoutes(
	channelID string,
	routes []spec.Route,
	extensions compiledExtensions,
) (
	map[protocol.Protocol]map[execution.Operation]RouteMode,
	map[routeKey]spec.RouteResolver,
	map[routeKey]spec.ResponsesStoreHandling,
	[]RouteDescriptor,
	error,
) {
	if len(routes) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("channel %q has no routes", channelID)
	}
	modes := make(map[protocol.Protocol]map[execution.Operation]RouteMode)
	resolvers := make(map[routeKey]spec.RouteResolver)
	responsesStoreHandlings := make(map[routeKey]spec.ResponsesStoreHandling)
	public := make([]RouteDescriptor, 0, len(routes))
	seen := make(map[routeKey]struct{}, len(routes))
	for _, candidate := range routes {
		key := routeKey{clientProtocol: candidate.ClientProtocol, operation: candidate.Operation}
		if !candidate.ClientProtocol.Valid() || !candidate.Operation.Valid() || !candidate.Mode.Valid() {
			return nil, nil, nil, nil, fmt.Errorf("channel %q has invalid route %q/%q", channelID, candidate.ClientProtocol, candidate.Operation)
		}
		if !validProtocolOperation(candidate.ClientProtocol, candidate.Operation) {
			return nil, nil, nil, nil, fmt.Errorf("channel %q has incompatible route %q/%q", channelID, candidate.ClientProtocol, candidate.Operation)
		}
		if _, duplicate := seen[key]; duplicate {
			return nil, nil, nil, nil, fmt.Errorf("channel %q has duplicate route %q/%q", channelID, candidate.ClientProtocol, candidate.Operation)
		}
		seen[key] = struct{}{}
		if isResponsesLifecycle(candidate.Operation) && candidate.Mode != execution.RouteNative {
			return nil, nil, nil, nil, fmt.Errorf("channel %q has converted Responses lifecycle route %q", channelID, candidate.Operation)
		}
		if !candidate.ResponsesStoreHandling.Valid() {
			return nil, nil, nil, nil, fmt.Errorf("channel %q has invalid Responses store handling", channelID)
		}
		responsesCreate := candidate.ClientProtocol == protocol.OpenAIResponses &&
			candidate.Operation == execution.OperationResponsesCreate
		switch {
		case responsesCreate && candidate.ResponsesStoreHandling == spec.ResponsesStoreHandlingNone:
			return nil, nil, nil, nil, fmt.Errorf("channel %q Responses create route has no store handling", channelID)
		case !responsesCreate && candidate.ResponsesStoreHandling != spec.ResponsesStoreHandlingNone:
			return nil, nil, nil, nil, fmt.Errorf("channel %q has Responses store handling on an incompatible route", channelID)
		case candidate.ResponsesStoreHandling == spec.ResponsesStoreHandlingUpstreamManaged &&
			(candidate.Mode != execution.RouteNative || containsRouteMode(
				candidate.PossibleModes,
				execution.RouteConverted,
			)):
			return nil, nil, nil, nil, fmt.Errorf("channel %q has upstream-managed store handling on a converted route", channelID)
		case responsesCreate:
			responsesStoreHandlings[key] = candidate.ResponsesStoreHandling
		}
		possibleModes := append([]RouteMode(nil), candidate.PossibleModes...)
		if candidate.Resolver != "" {
			resolver, ok := extensions.routeResolvers[candidate.Resolver]
			if !ok {
				return nil, nil, nil, nil, fmt.Errorf("channel %q references unknown route resolver %q", channelID, candidate.Resolver)
			}
			if len(possibleModes) == 0 {
				return nil, nil, nil, nil, fmt.Errorf("channel %q route resolver %q has no possible modes", channelID, candidate.Resolver)
			}
			seenModes := make(map[RouteMode]struct{}, len(possibleModes))
			for _, possible := range possibleModes {
				if !possible.Valid() {
					return nil, nil, nil, nil, fmt.Errorf("channel %q route resolver %q has invalid possible mode", channelID, candidate.Resolver)
				}
				seenModes[possible] = struct{}{}
			}
			if _, includesDefault := seenModes[candidate.Mode]; !includesDefault {
				return nil, nil, nil, nil, fmt.Errorf("channel %q route resolver %q omits its default mode", channelID, candidate.Resolver)
			}
			allowedModes := make(map[RouteMode]struct{}, len(seenModes))
			for possible := range seenModes {
				allowedModes[possible] = struct{}{}
			}
			resolvers[key] = func(upstreamModel string, defaultMode execution.RouteMode) execution.RouteMode {
				resolved := resolver(upstreamModel, defaultMode)
				if _, allowed := allowedModes[resolved]; !allowed {
					return ""
				}
				return resolved
			}
		} else if len(possibleModes) != 0 {
			return nil, nil, nil, nil, fmt.Errorf("channel %q static route declares possible modes", channelID)
		}
		if modes[candidate.ClientProtocol] == nil {
			modes[candidate.ClientProtocol] = make(map[execution.Operation]RouteMode)
		}
		modes[candidate.ClientProtocol][candidate.Operation] = candidate.Mode
		public = append(public, RouteDescriptor{
			ClientProtocol: candidate.ClientProtocol,
			Operation:      candidate.Operation,
			RouteMode:      candidate.Mode,
			ModelDependent: candidate.Resolver != "",
			PossibleModes:  possibleModes,
		})
	}
	return modes, resolvers, responsesStoreHandlings, public, nil
}

func containsRouteMode(modes []execution.RouteMode, want execution.RouteMode) bool {
	for _, mode := range modes {
		if mode == want {
			return true
		}
	}
	return false
}

func validProtocolOperation(clientProtocol protocol.Protocol, operation execution.Operation) bool {
	if clientProtocol == protocol.AudioTranscription || operation == execution.OperationAudioTranscription {
		return clientProtocol == protocol.AudioTranscription && operation == execution.OperationAudioTranscription
	}
	if clientProtocol == protocol.CodexLive {
		return operation == execution.OperationLiveCall
	}
	switch operation {
	case execution.OperationLiveCall:
		return false
	case execution.OperationChatCompletion:
		return clientProtocol != protocol.OpenAIResponses && clientProtocol != protocol.OpenAIImages &&
			clientProtocol != protocol.OpenAIEmbeddings && clientProtocol != protocol.OpenAIDecisions &&
			clientProtocol != protocol.Rerank && clientProtocol != protocol.Decisions &&
			clientProtocol != protocol.GeminiEmbeddings && clientProtocol != protocol.GeminiDecisions &&
			clientProtocol != protocol.AudioSpeech && clientProtocol != protocol.Mistral
	case execution.OperationCountTokens:
		return clientProtocol == protocol.Anthropic || clientProtocol == protocol.Gemini
	case execution.OperationResponsesCreate,
		execution.OperationResponsesRetrieve,
		execution.OperationResponsesDelete,
		execution.OperationResponsesCancel,
		execution.OperationResponsesInputItems,
		execution.OperationResponsesCompact,
		execution.OperationResponsesInputTokens,
		execution.OperationWebSearch,
		execution.OperationResponsesPassthrough:
		return clientProtocol == protocol.OpenAIResponses
	case execution.OperationImagesGenerate,
		execution.OperationImagesEdit:
		return clientProtocol == protocol.OpenAIImages
	case execution.OperationRerank:
		return clientProtocol == protocol.Rerank
	case execution.OperationDecisionsCreate:
		return clientProtocol == protocol.Decisions || clientProtocol == protocol.GeminiDecisions || clientProtocol == protocol.OpenAIDecisions
	case execution.OperationAudioSpeech:
		return clientProtocol == protocol.AudioSpeech
	case execution.OperationMistralOCR,
		execution.OperationMistralFIM,
		execution.OperationMistralAudioTranscription,
		execution.OperationMistralModeration,
		execution.OperationMistralChatModeration,
		execution.OperationMistralClassification,
		execution.OperationMistralVoices,
		execution.OperationMistralRealtimeTranscription:
		return clientProtocol == protocol.Mistral
	case execution.OperationEmbeddingsCreate:
		return clientProtocol == protocol.OpenAIEmbeddings || clientProtocol == protocol.GeminiEmbeddings
	case execution.OperationListModels:
		return clientProtocol != protocol.OpenAIResponses && clientProtocol != protocol.OpenAIImages &&
			clientProtocol != protocol.OpenAIEmbeddings && clientProtocol != protocol.OpenAIDecisions &&
			clientProtocol != protocol.Rerank &&
			clientProtocol != protocol.GeminiEmbeddings && clientProtocol != protocol.GeminiDecisions &&
			clientProtocol != protocol.AudioSpeech && clientProtocol != protocol.Mistral
	case execution.OperationProbe:
		return clientProtocol != protocol.OpenAIImages && clientProtocol != protocol.AudioSpeech && clientProtocol != protocol.Mistral
	default:
		return false
	}
}

func isResponsesLifecycle(operation execution.Operation) bool {
	switch operation {
	case execution.OperationResponsesRetrieve,
		execution.OperationResponsesDelete,
		execution.OperationResponsesCancel,
		execution.OperationResponsesInputItems,
		execution.OperationResponsesCompact,
		execution.OperationResponsesPassthrough:
		return true
	default:
		return false
	}
}

func validateTargetPolicy(source spec.Definition, params objectSchema) error {
	id := source.ID
	switch source.Provider.EndpointPolicy {
	case spec.EndpointSDKDefault:
		if source.Provider.FixedBaseURL != "" {
			return fmt.Errorf("channel %q combines SDK and fixed endpoints", id)
		}
	case spec.EndpointFixedWithOverride:
		if source.Provider.FixedBaseURL == "" || !schemaHasField(params, "base_url", false) {
			return fmt.Errorf("channel %q has an invalid fixed endpoint policy", id)
		}
	case spec.EndpointRequiredBaseURL:
		if source.Provider.FixedBaseURL != "" || !schemaHasField(params, "base_url", true) {
			return fmt.Errorf("channel %q has an invalid required endpoint policy", id)
		}
	case spec.EndpointCloudParams:
		if source.Provider.FixedBaseURL != "" || len(params) == 0 {
			return fmt.Errorf("channel %q has an invalid cloud endpoint policy", id)
		}
	case spec.EndpointNone:
		if source.Provider.FixedBaseURL != "" || len(params) != 0 {
			return fmt.Errorf("channel %q has target params for an endpoint-less provider", id)
		}
	default:
		return fmt.Errorf("channel %q has invalid endpoint policy %q", id, source.Provider.EndpointPolicy)
	}
	return nil
}

func schemaHasField(schema objectSchema, key string, required bool) bool {
	for _, field := range schema {
		if field.descriptor.Key == key && field.descriptor.Required == required {
			return true
		}
	}
	return false
}

func cloneConnection(source spec.Connection) spec.Connection {
	source.AuthorizationMethods = append([]spec.AuthorizationMethod(nil), source.AuthorizationMethods...)
	return source
}

func cloneCapabilityBindings(source spec.CapabilityBindings) spec.CapabilityBindings {
	return source
}

func publicCapabilities(
	source spec.CapabilityBindings,
	routes []spec.Route,
	providerKind spec.ProviderKind,
) CapabilityDescriptor {
	result := CapabilityDescriptor{
		ModelDiscovery:    source.ModelDiscovery != "",
		QuotaObservation:  source.QuotaObservation != "",
		CredentialActions: []CredentialAction{},
		OutboundProxy:     providerKind.SupportsOutboundProxy(),
	}
	if source.ResetCreditAction != "" {
		result.CredentialActions = append(result.CredentialActions, CredentialActionResetCredit)
	}
	for _, route := range routes {
		if route.Operation == execution.OperationListModels {
			result.ModelDiscovery = true
			break
		}
	}
	return result
}

func orderedProtocols(modes map[protocol.Protocol]map[execution.Operation]RouteMode) []protocol.Protocol {
	ordered := make([]protocol.Protocol, 0, len(modes))
	for _, clientProtocol := range protocol.DataPlaneProtocols() {
		if _, ok := modes[clientProtocol]; ok {
			ordered = append(ordered, clientProtocol)
		}
	}
	return ordered
}
