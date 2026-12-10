#!/usr/bin/env ruby
# frozen_string_literal: true

require "fileutils"
require "json"
require "open3"
require "optparse"
require "shellwords"
require "time"
require "tmpdir"

ROOT = File.expand_path("../..", __dir__)
LABEL = "com.u1tnk.shiori.phase0.probe"
PLIST_PATH = File.join(Dir.home, "Library", "LaunchAgents", "#{LABEL}.plist")
DEFAULT_OUT = "/tmp/shiori-phase0-launchd.json"
DUMMY_SERVICE_NAME = "shiori-phase0-dummy"

def resolve_login_path
  out, status = Open3.capture2("/bin/zsh", "-l", "-c", 'printf "__SHIORI_PATH__%s__END__" "$PATH"')
  return nil unless status.success?

  match = out.match(/__SHIORI_PATH__(.+?)__END__/)
  match ? match[1] : nil
rescue StandardError
  nil
end

def find_in_path(bin, path_str)
  return nil if path_str.nil? || path_str.empty?

  path_str.split(File::PATH_SEPARATOR).each do |dir|
    next if dir.empty?

    candidate = File.join(dir, bin)
    return candidate if File.file?(candidate) && File.executable?(candidate)
  end
  nil
end

def run_limited(cmd, env: {}, timeout: 10)
  start = Process.clock_gettime(Process::CLOCK_MONOTONIC)
  stdout_str = +""
  stderr_str = +""
  status = nil
  timed_out = false

  Open3.popen3(env, *cmd) do |stdin, stdout, stderr, wait_thr|
    stdin.close
    out_t = Thread.new { stdout.read(4096).to_s }
    err_t = Thread.new { stderr.read(4096).to_s }
    unless wait_thr.join(timeout)
      timed_out = true
      begin
        Process.kill("KILL", wait_thr.pid)
      rescue StandardError
        nil
      end
      wait_thr.join(2)
    end
    status = wait_thr.value
    stdout_str = out_t.value
    stderr_str = err_t.value
  end

  elapsed_ms = ((Process.clock_gettime(Process::CLOCK_MONOTONIC) - start) * 1000).round
  {
    ok: !timed_out && status&.success? == true,
    exitCode: status&.exitstatus,
    timedOut: timed_out,
    elapsedMs: elapsed_ms,
    stdoutFirstLine: stdout_str.lines.first&.strip,
    stderrFirstLine: stderr_str.lines.first&.strip
  }
rescue StandardError => e
  { ok: false, error: "#{e.class}: #{e.message}" }
end

def check_provider(name, args, current_path, login_path)
  current_bin = find_in_path(name, current_path)
  login_bin = find_in_path(name, login_path)
  bin = current_bin || login_bin
  result = {
    foundInCurrentPath: current_bin,
    foundInLoginPath: login_bin
  }
  if bin
    probe_env = login_path ? { "PATH" => login_path } : {}
    result[:versionCheck] = run_limited([bin, *args], env: probe_env, timeout: 10)
  end
  result
end

def check_tcc_dir(path)
  return { path: path, exists: false } unless File.exist?(path)

  entries = Dir.entries(path)
  { path: path, exists: true, readable: true, entryCount: entries.length }
rescue Errno::EPERM, Errno::EACCES => e
  { path: path, exists: true, readable: false, error: e.class.name }
rescue StandardError => e
  { path: path, exists: true, readable: false, error: "#{e.class}: #{e.message}" }
end

def check_keychain
  info = run_limited(["/usr/bin/security", "show-keychain-info"], timeout: 5)
  dummy = run_limited(
    ["/usr/bin/security", "find-generic-password", "-a", ENV.fetch("USER", ""), "-s", DUMMY_SERVICE_NAME, "-w"],
    timeout: 5
  )
  # Never record the dummy password value itself; only record whether read succeeded.
  dummy.delete(:stdoutFirstLine)
  {
    loginKeychainInfo: info,
    dummyItemRead: dummy
  }
end

def check_state_dir
  root = if ENV["SHIORI_STATE_DIR"] && !ENV["SHIORI_STATE_DIR"].empty?
           File.expand_path(ENV["SHIORI_STATE_DIR"])
         elsif ENV["XDG_STATE_HOME"] && ENV["XDG_STATE_HOME"].start_with?("/")
           File.join(ENV["XDG_STATE_HOME"], "shiori")
         else
           File.join(Dir.home, ".local", "state", "shiori")
         end
  exists = Dir.exist?(root)
  writable = false
  write_err = nil
  if exists
    probe_file = File.join(root, ".phase0-write-probe-#{Process.pid}")
    begin
      File.write(probe_file, "ok\n")
      File.delete(probe_file)
      writable = true
    rescue StandardError => e
      write_err = "#{e.class}: #{e.message}"
    end
  end
  { root: root, exists: exists, writable: writable, writeError: write_err }
end

def run_check(out_path:, delay:)
  sleep(delay) if delay > 0

  current_path = ENV["PATH"].to_s
  login_path = resolve_login_path

  providers = {
    codex: check_provider("codex", ["--version"], current_path, login_path),
    pi: check_provider("pi", ["--version"], current_path, login_path),
    agy: check_provider("agy", ["acp", "--help"], current_path, login_path),
    claude: check_provider("claude", ["--version"], current_path, login_path),
    cursorAgent: check_provider("cursor-agent", ["--version"], current_path, login_path),
    agent: check_provider("agent", ["--version"], current_path, login_path),
    aiQuota: check_provider("ai-quota", ["--help"], current_path, login_path)
  }

  go_bin = find_in_path("go", current_path) || find_in_path("go", login_path)
  tailscale = if go_bin
                probe_env = login_path ? { "PATH" => login_path } : {}
                run_limited([go_bin, "run", "./scripts/phase0/tlsprobe", "--mode", "detect"], env: probe_env, timeout: 15)
              else
                { ok: false, error: "go binary not found" }
              end

  report = {
    checkedAt: Time.now.iso8601,
    uid: Process.uid,
    pid: Process.pid,
    cwd: Dir.pwd,
    xpcServiceName: ENV["XPC_SERVICE_NAME"],
    env: {
      PATH: current_path,
      HOME: ENV["HOME"],
      XDG_STATE_HOME: ENV["XDG_STATE_HOME"],
      SHIORI_STATE_DIR: ENV["SHIORI_STATE_DIR"]
    },
    resolvedLoginPath: login_path,
    stateDir: check_state_dir,
    keychain: check_keychain,
    tcc: {
      repoRoot: check_tcc_dir(ROOT),
      desktop: check_tcc_dir(File.join(Dir.home, "Desktop")),
      documents: check_tcc_dir(File.join(Dir.home, "Documents"))
    },
    providers: providers,
    tailscaleDetect: tailscale
  }

  json = JSON.pretty_generate(report)
  if out_path
    File.write(out_path, "#{json}\n")
    puts "Wrote Phase 0 probe report: #{out_path}"
  else
    puts json
  end
end

def xml_escape(str)
  str.to_s.gsub("&", "&amp;").gsub("<", "&lt;").gsub(">", "&gt;")
end

def install_agent(delay:, out_path:, with_login_path:)
  ruby_bin = RbConfig.ruby
  script_path = File.expand_path(__FILE__)
  FileUtils.mkdir_p(File.dirname(PLIST_PATH))

  env_xml = +""
  if with_login_path
    lp = resolve_login_path || ENV["PATH"].to_s
    env_xml = <<~XML
      <key>EnvironmentVariables</key>
      <dict>
        <key>PATH</key>
        <string>#{xml_escape(lp)}</string>
        <key>HOME</key>
        <string>#{xml_escape(Dir.home)}</string>
      </dict>
    XML
  end

  plist = <<~PLIST
    <?xml version="1.0" encoding="UTF-8"?>
    <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
    <plist version="1.0">
    <dict>
      <key>Label</key>
      <string>#{LABEL}</string>
      <key>ProgramArguments</key>
      <array>
        <string>#{xml_escape(ruby_bin)}</string>
        <string>#{xml_escape(script_path)}</string>
        <string>check</string>
        <string>--delay</string>
        <string>#{delay}</string>
        <string>--out</string>
        <string>#{xml_escape(out_path)}</string>
      </array>
      <key>WorkingDirectory</key>
      <string>#{xml_escape(ROOT)}</string>
      #{env_xml}
      <key>RunAtLoad</key>
      <true/>
      <key>KeepAlive</key>
      <false/>
      <key>StandardOutPath</key>
      <string>/tmp/shiori-phase0-launchd.stdout.log</string>
      <key>StandardErrorPath</key>
      <string>/tmp/shiori-phase0-launchd.stderr.log</string>
    </dict>
    </plist>
  PLIST

  File.write(PLIST_PATH, plist)
  domain = "gui/#{Process.uid}"
  system("/bin/launchctl", "bootout", "#{domain}/#{LABEL}", out: File::NULL, err: File::NULL)
  ok = system("/bin/launchctl", "bootstrap", domain, PLIST_PATH)
  abort("launchctl bootstrap failed") unless ok

  puts "Bootstrapped #{LABEL} (#{domain})"
  puts "Report destination: #{out_path}"
  if delay > 0
    puts "Delay: #{delay}s — Press Ctrl+Cmd+Q to lock the screen now. Unlock it after #{delay + 5} seconds to see the result."
  end
end

def cleanup_agent
  domain = "gui/#{Process.uid}"
  system("/bin/launchctl", "bootout", "#{domain}/#{LABEL}", out: File::NULL, err: File::NULL)
  FileUtils.rm_f(PLIST_PATH)
  puts "Cleaned up #{LABEL} (#{PLIST_PATH})"
end

def start_tlsprobe(bin:, mode:, port:, dir:)
  cmd = [bin, "--mode", mode, "--port", port.to_s, "--dir", dir]
  stdin, stdout, stderr, wait_thr = Open3.popen3(*cmd, chdir: ROOT)
  stdin.close
  line = stdout.gets
  unless line
    err = stderr.read
    wait_thr.join(2)
    abort("Could not start tlsprobe (#{mode}):\n#{err}")
  end
  info = JSON.parse(line)
  [info, stdout, stderr, wait_thr]
end

def stop_tlsprobe(stdout, stderr, wait_thr)
  begin
    Process.kill("TERM", wait_thr.pid)
  rescue StandardError
    nil
  end
  unless wait_thr.join(5)
    begin
      Process.kill("KILL", wait_thr.pid)
    rescue StandardError
      nil
    end
    wait_thr.join(2)
  end
  err_out = stderr.read
  stdout.close unless stdout.closed?
  stderr.close unless stderr.closed?
  err_out
end

def run_tls_e2e(port:)
  Dir.mktmpdir("shiori-phase0-e2e-") do |tmp|
    probe_bin = File.join(tmp, "tlsprobe")
    ok_build = system("go", "build", "-o", probe_bin, "./scripts/phase0/tlsprobe", chdir: ROOT)
    abort("Could not build tlsprobe") unless ok_build

    legit_dir = File.join(tmp, "legit")
    impostor_dir = File.join(tmp, "impostor")
    client_bin = File.join(tmp, "verify-pin")
    ok_client = system(
      "swiftc", "-swift-version", "6", "-o", client_bin,
      "scripts/phase0/verify_pin.swift", "scripts/phase0/client/main.swift", chdir: ROOT
    )
    abort("Could not build the Swift TLS probe") unless ok_client

    puts "=== 1. Legit TLS 1.3 server on Tailscale IP ==="
    info, stdout, stderr, thr = start_tlsprobe(bin: probe_bin, mode: "serve", port: port, dir: legit_dir)
    url = info.fetch("url")
    pin = info.fetch("caSpkiPin")
    puts "Started legit server: #{url} (caSpkiPin=#{pin})"

    begin
      ok1 = system(client_bin, "--url", "#{url}/health", "--pin", pin, "--expect", "ok")
      abort("Legit TLS pin verification failed") unless ok1

      ok2 = system(client_bin, "--url", "#{url}/redirect", "--pin", pin, "--expect", "reject-redirect")
      abort("Redirect rejection verification failed") unless ok2
    ensure
      legit_err = stop_tlsprobe(stdout, stderr, thr)
      puts "Legit server stopped: #{legit_err.strip}"
    end

    puts "=== 2. Impostor server on same Tailscale IP:port (port hijacking simulation) ==="
    imp_info, imp_stdout, imp_stderr, imp_thr = start_tlsprobe(bin: probe_bin, mode: "impostor", port: port, dir: impostor_dir)
    puts "Started impostor server: #{imp_info.fetch("url")} (impostorPin=#{imp_info.fetch("caSpkiPin")})"

    imp_err = ""
    begin
      ok3 = system(client_bin, "--url", "#{url}/health", "--pin", pin, "--expect", "reject-tls")
      abort("Impostor TLS rejection failed") unless ok3
    ensure
      imp_err = stop_tlsprobe(imp_stdout, imp_stderr, imp_thr)
      puts "Impostor server stopped: #{imp_err.strip}"
    end

    hits_match = imp_err.match(/PHASE0_HITS=(\d+)/)
    hits = hits_match ? hits_match[1].to_i : -1
    abort("Impostor received HTTP requests (PHASE0_HITS=#{hits})!") unless hits == 0

    puts "ALL PHASE 0 TLS E2E CHECKS PASSED (impostor hits = 0)"
  end
end

subcmd = ARGV.shift
opts = { delay: 0, out: nil, with_login_path: false, port: 14318 }

parser = OptionParser.new do |o|
  o.on("--delay SEC", Integer) { |v| opts[:delay] = v }
  o.on("--out PATH", String) { |v| opts[:out] = v }
  o.on("--with-login-path") { opts[:with_login_path] = true }
  o.on("--port PORT", Integer) { |v| opts[:port] = v }
end
parser.parse!(ARGV)

case subcmd
when "check"
  run_check(out_path: opts[:out], delay: opts[:delay])
when "install"
  install_agent(delay: opts[:delay], out_path: opts[:out] || DEFAULT_OUT, with_login_path: opts[:with_login_path])
when "cleanup"
  cleanup_agent
when "tls-e2e"
  run_tls_e2e(port: opts[:port])
else
  warn <<~USAGE
    Usage:
      ruby scripts/phase0/launchd_probe.rb check [--delay SEC] [--out PATH]
      ruby scripts/phase0/launchd_probe.rb install [--delay 15] [--out PATH] [--with-login-path]
      ruby scripts/phase0/launchd_probe.rb cleanup
      ruby scripts/phase0/launchd_probe.rb tls-e2e [--port 14318]
  USAGE
  exit 2
end
