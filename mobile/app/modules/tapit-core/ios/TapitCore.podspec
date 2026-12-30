Pod::Spec.new do |s|
  s.name = 'TapitCore'
  s.version = '0.4.1'
  s.summary = 'Tapit local device transport'
  s.author = 'Tapit'
  s.homepage = 'https://tapit.invalid'
  s.source = { :git => 'file://' + File.expand_path('../../..', __dir__) }
  s.license = { :type => 'Private' }
  s.platform = :ios, '16.4'
  s.swift_version = '5.9'
  s.static_framework = true
  s.source_files = '*.{swift,h,m}'
  s.public_header_files = 'TapitAPI.h'
  s.frameworks = 'AVFoundation', 'WebKit', 'Security', 'ImageIO', 'Vision', 'SystemConfiguration', 'Network', 'CoreFoundation', 'UserNotifications'
  s.libraries = 'resolv'
  s.dependency 'ExpoModulesCore'
  s.pod_target_xcconfig = { 'DEFINES_MODULE' => 'YES', 'ENABLE_USER_SCRIPT_SANDBOXING' => 'NO' }
  s.user_target_xcconfig = { 'OTHER_LDFLAGS' => '$(inherited) -force_load "$(PODS_CONFIGURATION_BUILD_DIR)/libtapit.a"' }
  s.script_phase = {
    :name => 'Compile Tapit Go client',
    :script => 'export PATH="$PATH:/opt/homebrew/bin:/usr/local/bin"; export BUILT_PRODUCTS_DIR="$PODS_CONFIGURATION_BUILD_DIR"; bash "$PODS_TARGET_SRCROOT/../../../tool/native.sh" ios',
    :execution_position => :before_compile
  }
end
