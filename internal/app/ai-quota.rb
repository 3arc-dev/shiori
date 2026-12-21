#!/usr/bin/env ruby
# frozen_string_literal: true

require "json"
require "date"
require "net/http"
require "optparse"
require "time"
require "timeout"

module AIQuota
  TOOLS = %w[codex opencode agy grokbot].freeze
  # Read Antigravity usage through the installed CLI in headless mode.
  AGY_ENABLED = true
  TIMEOUT = 15
  # Grok Bot writes its daily quota result in the morning. Mark old results as stale.
  GROKBOT_STALE = 26 * 3600

  class Error < StandardError; end

  def self.row(tool, window, remaining, reset, note)
    time = reset.is_a?(Numeric) ? Time.at(reset) : (Time.parse(reset) if reset)
    { tool: tool, window: window, remaining: remaining, reset: time&.localtime&.iso8601, note: note }
  end

  def self.percent(value)
    raise Error, "invalid quota response" unless value.is_a?(Numeric) && value.finite? && value.between?(0, 100)
    value
  end

  def self.window(minutes)
    return "unknown" unless minutes.is_a?(Numeric) && minutes.positive?
    return "weekly" if minutes == 10_080
    return "#{minutes / 60}h" if (minutes % 60).zero?
    "#{minutes}m"
  end

  # List Antigravity Claude and GPT (3p) windows before Gemini. Put unknown windows last.
  def self.window_group(window)
    case window
    when /\A3p-/ then 0
    when /\Agemini-/ then 1
    when nil, "unknown", "-", "disabled" then 2
    else 0
    end
  end

  # Sort by the window length in seconds. Put unknown windows last.
  def self.window_seconds(window)
    case window
    when nil, "unknown", "-", "disabled" then Float::INFINITY
    else
      s = window.sub(/\A(gemini|3p)-/, "")
      case s
      when "weekly" then 168 * 3600
      when "monthly" then 30 * 24 * 3600
      when /\A(\d+)h\z/ then Regexp.last_match(1).to_i * 3600
      when /\A(\d+)m\z/ then Regexp.last_match(1).to_i * 60
      else Float::INFINITY
      end
    end
  end

  def self.time_left(r, now)
    return nil if r[:note] == "disabled" || !r[:reset]
    reset = Time.parse(r[:reset])
    seconds = case r[:window]
              when "5h", /-5h\z/ then 5 * 3600
              when "weekly", /-weekly\z/ then 168 * 3600
              when "monthly"
                date = reset.to_date << 1
                previous = Time.new(date.year, date.month, date.day, reset.hour, reset.min, reset.sec + reset.subsec, reset.utc_offset)
                reset - previous
              when /\A(\d+)h\z/ then Regexp.last_match(1).to_i * 3600
              when /\A(\d+)m\z/ then Regexp.last_match(1).to_i * 60
              end
    return nil unless seconds&.positive?
    ((reset - now).clamp(0, Float::INFINITY).to_f / seconds * 100).round(1)
  rescue ArgumentError, TypeError
    nil
  end

  def self.codex_rows(limits, note, live:)
    rows = %w[primary secondary].map do |name|
      item = limits[name]
      next unless item.is_a?(Hash)
      used = item[live ? "usedPercent" : "used_percent"]
      minutes = item[live ? "windowDurationMins" : "window_minutes"]
      reset = item[live ? "resetsAt" : "resets_at"]
      row("codex", window(minutes), 100 - percent(used), reset, note)
    end.compact
    raise Error, "quota unavailable" if rows.empty?
    rows
  end

  def self.codex_live
    reader, writer = IO.pipe
    input_reader, input_writer = IO.pipe
    pid = Process.spawn(ENV["SHIORI_CODEX_BIN"].to_s.empty? ? "codex" : ENV["SHIORI_CODEX_BIN"], "app-server", in: input_reader, out: writer, err: File::NULL, pgroup: true)
    input_reader.close
    writer.close
    request = ->(message) { input_writer.puts(JSON.generate(message)); input_writer.flush }
    response = lambda do |id|
      loop do
        line = reader.gets or raise Error, "app-server closed"
        message = JSON.parse(line)
        next unless message["id"] == id
        raise Error, "app-server request failed" if message["error"]
        break message.fetch("result")
      end
    end
    request.call({ id: 1, method: "initialize", params: { clientInfo: { name: "ai-quota", version: "1.0" } } })
    response.call(1)
    request.call({ method: "initialized" })
    request.call({ id: 2, method: "account/rateLimits/read" })
    codex_rows(response.call(2).fetch("rateLimits"), "live", live: true)
  ensure
    [reader, writer, input_reader, input_writer].compact.each { |io| io.close unless io.closed? }
    if pid
      begin
        Process.kill("KILL", -pid)
      rescue Errno::ESRCH
        nil
      end
      Process.wait(pid) rescue nil
    end
  end

  def self.codex_history(home)
    newest = nil
    Dir.glob(File.join(home, ".codex/sessions/**/*.jsonl")).each do |path|
      File.foreach(path) do |line|
        begin
          event = JSON.parse(line)
          next unless event.dig("payload", "type") == "token_count" && event.dig("payload", "rate_limits").is_a?(Hash)
          time = Time.parse(event.fetch("timestamp"))
          next if newest && newest[0] >= time
          rows = codex_rows(event["payload"]["rate_limits"], "last seen at #{time.localtime.strftime('%Y-%m-%d %H:%M')}", live: false)
          newest = [time, rows]
        rescue JSON::ParserError, ArgumentError, KeyError, Error, TypeError
          next
        end
      end
    rescue Errno::ENOENT, Errno::EACCES
      next
    end
    raise Error, "live unavailable; no saved quota" unless newest
    newest[1]
  end

  def self.codex(home)
    # Leave time for the local fallback if the app server stalls.
    Timeout.timeout(8) { codex_live }
  rescue StandardError
    codex_history(home)
  end

  def self.opencode_key(home)
    key = ENV["OPENCODE_API_KEY"]
    return key unless key.nil? || key.empty?

    # Use the OpenCode credentials file when no key is set explicitly.
    path = File.join(home, ".local/share/opencode/auth.json")
    key = JSON.parse(File.read(path)).dig("opencode-go", "key")
    key if key.is_a?(String) && !key.empty?
  rescue Errno::ENOENT, Errno::EACCES, JSON::ParserError, TypeError
    nil
  end

  def self.opencode(home)
    key = opencode_key(home)
    raise Error, "API key unavailable" unless key

    uri = URI("https://opencode.ai/inference/go/v1/usage")
    request = Net::HTTP::Get.new(uri)
    request["Authorization"] = "Bearer #{key}"
    response = Net::HTTP.start(uri.host, uri.port, use_ssl: true, open_timeout: 10, read_timeout: 10) { |http| http.request(request) }
    raise Error, "HTTP #{response.code}" unless response.is_a?(Net::HTTPSuccess)
    usage = JSON.parse(response.body).fetch("usage")
    { "rolling" => "5h", "weekly" => "weekly", "monthly" => "monthly" }.map do |name, label|
      item = usage.fetch(name)
      row("opencode", label, 100 - percent(item.fetch("percent")), item.fetch("resetsAt"), "live")
    end
  end

  def self.find_agy
    return ENV["SHIORI_AGY_BIN"] unless ENV["SHIORI_AGY_BIN"].to_s.empty?
    paths = ENV.fetch("PATH", "").split(File::PATH_SEPARATOR).map { |dir| File.join(dir, "agy") }
    paths.concat(Dir.glob("/Applications/Antigravity.app/**/agy"))
    paths.find { |path| File.file?(path) && File.executable?(path) }
  end

  def self.command(*args)
    reader, writer = IO.pipe
    pid = Process.spawn(*args, out: writer, err: File::NULL, pgroup: true)
    writer.close
    output = reader.read
    _, status = Process.wait2(pid)
    pid = nil
    raise Error, "command failed" unless status.success?
    output
  ensure
    [reader, writer].compact.each { |io| io.close unless io.closed? }
    if pid
      begin
        Process.kill("KILL", -pid)
      rescue Errno::ESRCH
        nil
      end
      Process.wait(pid) rescue nil
    end
  end

  def self.agy
    binary = find_agy or raise Error, "agy not found"
    version = command(binary, "--version").strip
    match = /\A(?:agy\s+)?(\d+)\.(\d+)\.(\d+)\z/i.match(version)
    raise Error, "agy version unknown" unless match
    raise Error, "agy version older than 1.1.11" if (match.captures.map(&:to_i) <=> [1, 1, 11]) < 0
    data = JSON.parse(command(binary, "-p", "/usage", "--output-format", "json"))
    rows = data.fetch("command").fetch("data").fetch("groups").flat_map do |group|
      group.fetch("buckets").map do |bucket|
        id = bucket.fetch("id")
        raise Error, "invalid bucket id" unless id.is_a?(String) && id.match?(/\A(?:gemini|3p)-(?:5h|weekly)\z/)
        # Unavailable windows, such as the five-hour Claude/GPT window, have no reset time.
        next row("agy", id, nil, nil, "disabled") if bucket["disabled"]
        row("agy", id, percent(bucket.fetch("remaining_fraction") * 100), bucket.fetch("reset_time"), "live")
      end
    end
    raise Error, "quota unavailable" if rows.empty?
    rows
  end

  def self.find_grok(home)
    candidates = []
    value = ENV["SHIORI_GROK_BIN"]
    unless value.nil? || value.empty?
      if value.include?("/")
        candidates << value
      else
        candidates.concat(ENV.fetch("PATH", "").split(File::PATH_SEPARATOR).map { |dir| File.join(dir, value) })
      end
    end
    candidates.concat(ENV.fetch("PATH", "").split(File::PATH_SEPARATOR).map { |dir| File.join(dir, "grok") })
    candidates << File.join(home, ".grok/bin/grok")
    candidates << File.join(home, ".local/bin/grok")
    candidates.find { |path| File.file?(path) && File.executable?(path) }
  end

  def self.grok_live(home)
    binary = find_grok(home) or raise Error, "grok not found"
    data = JSON.parse(command(binary, "usage", "--json"))
    raise Error, "quota unavailable" unless data["status"] == "ok"
    used = data["usedPercent"]
    raise Error, "quota unavailable" unless used.is_a?(Numeric)
    window_name = data["period"].is_a?(String) && !data["period"].empty? ? data["period"] : "weekly"
    [row("grokbot", window_name, 100 - percent(used), data["resetsAt"], "live")]
  end

  def self.grokbot_cache(home)
    File.join(ENV.fetch("XDG_STATE_HOME", File.join(home, ".local/state")), "ai-quota", "grokbot.json")
  end

  def self.grokbot_cache_rows(home, now: Time.now)
    data = JSON.parse(File.read(grokbot_cache(home)))
    checked = Time.parse(data.fetch("checked_at"))
    reset = data.fetch("resets_at")
    stale = now - checked > GROKBOT_STALE || Time.parse(reset) < now
    note = "#{stale ? 'stale, ' : ''}bot read #{checked.localtime.strftime('%m-%d %H:%M')}"
    [row("grokbot", "weekly", percent(data.fetch("remaining_percent")), reset, note)]
  rescue Errno::ENOENT
    raise Error, "no saved quota"
  end

  def self.grokbot(home, now: Time.now)
    Timeout.timeout(8) { grok_live(home) }
  rescue StandardError
    grokbot_cache_rows(home, now: now)
  end

  def self.agy_enabled?
    AGY_ENABLED
  end

  def self.collect(selected, home: Dir.home)
    threads = selected.map do |tool|
      Thread.new do
        begin
          if tool == "agy" && !agy_enabled?
            [row(tool, "-", nil, nil, "disabled")]
          else
            Timeout.timeout(TIMEOUT) { tool == "agy" ? agy : public_send(tool, home) }
          end
        rescue Timeout::Error
          [row(tool, "-", nil, nil, "timeout")]
        rescue Error => e
          [row(tool, "-", nil, nil, e.message)]
        rescue StandardError
          [row(tool, "-", nil, nil, "invalid response or unavailable")]
        end
      end
    end
    threads.flat_map(&:value)
  end

  def self.render(rows, json: false, now: Time.now)
    tool_index = TOOLS.map.with_index.to_h
    rows = rows.sort_by { |r| [tool_index.fetch(r[:tool], TOOLS.size), window_group(r[:window]), window_seconds(r[:window])] }
    enriched = rows.map { |r| r.merge(time_left: time_left(r, now)) }
    return JSON.pretty_generate(enriched) if json
    lines = enriched.map do |r|
      reset = if r[:reset]
                t = Time.parse(r[:reset]).localtime
                mins = [(t - now).ceil / 60, 0].max
                relative = mins >= 1440 ? "#{mins / 1440}d#{(mins % 1440) / 60}h" : "#{mins / 60}h#{mins % 60}m"
                "#{t.strftime('%Y-%m-%d %H:%M')} (in #{relative})"
              else
                "-"
              end
      [r[:tool], r[:window], r[:remaining] ? "#{r[:remaining].round(1)}%" : "-", r[:time_left] ? "#{r[:time_left]}%" : "-", reset, r[:note]]
    end
    headers = ["Tool", "Window", "Remaining", "Time left", "Reset (local)", "Note"]
    widths = headers.each_index.map { |i| ([headers[i].size] + lines.map { |line| line[i].size }).max }
    ([headers] + lines).map { |line| line.each_with_index.map { |value, i| value.ljust(widths[i]) }.join("  ").rstrip }.join("\n")
  end

  def self.run(args)
    only = TOOLS
    skip = []
    json = false
    parser = OptionParser.new do |opts|
      opts.banner = "Usage: ai-quota [--only codex,opencode,agy,grokbot] [--skip agy] [--json]"
      opts.on("--only TOOLS", Array) { |v| only = v }
      opts.on("--skip TOOLS", Array) { |v| skip = v }
      opts.on("--json") { json = true }
    end
    parser.parse!(args)
    raise OptionParser::InvalidArgument, "unknown tool" unless ((only + skip) - TOOLS).empty?
    raise OptionParser::InvalidArgument, "unexpected arguments" unless args.empty?
    puts render(collect(TOOLS.select { |name| only.include?(name) && !skip.include?(name) }), json: json)
  rescue OptionParser::ParseError => e
    warn e.message
    exit 2
  end
end

AIQuota.run(ARGV) if $PROGRAM_NAME == __FILE__
