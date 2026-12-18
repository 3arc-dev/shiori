#!/usr/bin/env ruby
# frozen_string_literal: true

require "fileutils"

root = File.expand_path("..", __dir__)
macos_dir = File.join(root, "macos")
app_bundle = File.join(macos_dir, "build", "shiori.app")
contents_dir = File.join(app_bundle, "Contents")
macos_bin_dir = File.join(contents_dir, "MacOS")
resources_dir = File.join(contents_dir, "Resources")

def run!(*cmd, env: {}, chdir: nil)
  opts = chdir ? { chdir: chdir } : {}
  ok = system(env, *cmd, **opts)
  abort("Command failed: #{cmd.join(' ')}") unless ok
end

run!("swift", "build", "-c", "release", "--package-path", macos_dir)

built_binary = File.join(macos_dir, ".build", "release", "shiori")
abort("Built binary not found: #{built_binary}") unless File.exist?(built_binary)

FileUtils.rm_rf(app_bundle)
FileUtils.mkdir_p([macos_bin_dir, File.join(resources_dir, "bin")])

FileUtils.cp_r(File.join(macos_dir, ".build", "release", "Shiori_ShioriShared.bundle"), resources_dir)
FileUtils.cp_r(File.join(macos_dir, ".build", "release", "Shiori_ShioriApp.bundle"), resources_dir)
FileUtils.cp(built_binary, File.join(macos_bin_dir, "shiori"))
File.chmod(0o755, File.join(macos_bin_dir, "shiori"))

core_dest = File.join(resources_dir, "bin", "shiori")
go_env = { "GOTOOLCHAIN" => "local", "CGO_ENABLED" => "0" }
# Embed the HEAD commit hash in the packaged build's version.
# A normal go build falls back to vcs.revision from debug.ReadBuildInfo.
commit = `git -C #{root} rev-parse --short=12 HEAD`.strip
version = commit.empty? ? "dev" : "dev-#{commit}"
ldflags = "-X github.com/3arc-dev/shiori/internal/cli.buildVersion=#{version}"
if system("command -v mise >/dev/null 2>&1")
  run!("mise", "exec", "--", "go", "build", "-ldflags", ldflags, "-o", core_dest, "./cmd/shiori", env: go_env, chdir: root)
else
  run!("go", "build", "-ldflags", ldflags, "-o", core_dest, "./cmd/shiori", env: go_env, chdir: root)
end
File.chmod(0o755, core_dest)

icon_src = File.join(macos_dir, "Resources", "AppIcon.icns")
FileUtils.cp(icon_src, File.join(resources_dir, "AppIcon.icns")) if File.exist?(icon_src)

info_plist = <<~PLIST
  <?xml version="1.0" encoding="UTF-8"?>
  <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
  <plist version="1.0">
  <dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>en</string>
    <key>CFBundleExecutable</key>
    <string>shiori</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>dev.3arc.shiori</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>shiori</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>0.1.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>CFBundleURLTypes</key>
    <array>
      <dict>
        <key>CFBundleURLName</key>
        <string>dev.3arc.shiori.url</string>
        <key>CFBundleURLSchemes</key>
        <array>
          <string>shiori</string>
        </array>
      </dict>
    </array>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
  </dict>
  </plist>
PLIST
File.write(File.join(contents_dir, "Info.plist"), info_plist)

run!("codesign", "--force", "--deep", "--sign", "-", app_bundle)

puts "Built macOS native app: #{app_bundle}"
