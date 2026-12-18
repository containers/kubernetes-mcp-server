package config

var providerConfigRegistry = newExtendedConfigRegistry[ProviderConfig]()

func RegisterProviderConfig(name string, parser ProviderConfigParser) {
	providerConfigRegistry.register(name, parser)
}
