"""Render one diagram in an ephemeral, non-interactive WebKit view."""

import sys
from pathlib import Path

import gi

gi.require_version("WebKit", "6.0")
gi.require_version("Gtk", "4.0")
from gi.repository import GLib, Gtk, WebKit

# Only the bundled library runs as script. Diagram text is a function argument.
PAGE = """<!doctype html><html><head>
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'">
<style>body { margin: 0; background: white } svg { display: block }</style>
</head><body></body></html>"""
RENDER = """
mermaid.initialize({startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true});
const {svg} = await mermaid.render('diagram', source);
document.body.innerHTML = svg;
await document.fonts.ready;
const diagram = document.querySelector('svg');
const {width, height} = diagram.viewBox.baseVal;
const scale = Math.min(2, 1600 / width, 2400 / height);
const w = Math.ceil(width * scale), h = Math.ceil(height * scale);
diagram.style.maxWidth = 'none';
diagram.setAttribute('width', w);
diagram.setAttribute('height', h);
return [w, h].join(',');
"""


def snapshot(view, result):
    try:
        texture = view.get_snapshot_finish(result)
        if 0 < texture.get_width() <= 1600 and 0 < texture.get_height() <= 2400:
            sys.stdout.buffer.write(texture.save_to_png_bytes().get_data())
    finally:
        loop.quit()


def rendered(view, result):
    try:
        size = view.call_async_javascript_function_finish(result).to_string()
        width, height = map(int, size.split(","))
        if not (0 < width <= 1600 and 0 < height <= 2400):
            loop.quit()
            return
        view.allocate(width, height, -1, None)
        view.get_snapshot(WebKit.SnapshotRegion.VISIBLE, WebKit.SnapshotOptions.NONE, None, snapshot)
    except (GLib.Error, ValueError):
        loop.quit()


def ready(view, result):
    try:
        view.evaluate_javascript_finish(result)
        args = GLib.Variant("a{sv}", {"source": GLib.Variant("s", source)})
        view.call_async_javascript_function(RENDER, -1, args, None, None, None, rendered)
    except GLib.Error:
        loop.quit()


def loaded(view, event):
    if event == WebKit.LoadEvent.FINISHED:
        view.evaluate_javascript(script, -1, None, None, None, ready)


def navigation(view, decision, kind):
    if kind == WebKit.PolicyDecisionType.NAVIGATION_ACTION:
        if decision.get_navigation_action().get_request().get_uri() == "about:blank":
            return False
    decision.ignore()
    return True


source = sys.stdin.buffer.read(32769)
if not source or len(source) > 32768:
    sys.exit(1)
source = source.decode("utf-8")
script = Path(__file__).with_name("mermaid.min.js").read_text(encoding="utf-8") + "\n;void 0"
Gtk.init()
loop = GLib.MainLoop()
view = WebKit.WebView(network_session=WebKit.NetworkSession.new_ephemeral())
view.get_settings().set_enable_javascript_markup(False)
view.connect("decide-policy", navigation)
view.connect("load-changed", loaded)
view.connect("web-process-terminated", lambda *_: loop.quit())
view.allocate(1000, 800, -1, None)
view.load_html(PAGE, None)
loop.run()
