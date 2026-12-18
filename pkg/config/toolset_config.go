package config

var toolsetConfigRegistry = newExtendedConfigRegistry[ExtendedConfig]()

func RegisterToolsetConfig(name string, parser ExtendedConfigParser) {
	toolsetConfigRegistry.register(name, parser)
}
