const { getDefaultConfig } = require('expo/metro-config')
const config = getDefaultConfig(__dirname)
config.resolver.blockList = /[/\\]\.local[/\\]/
config.useWatchman = false
module.exports = config
