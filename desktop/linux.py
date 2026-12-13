#!/usr/bin/python3
"""A desktop window for an AgentTether HTTPS console."""
import os
from pathlib import Path
import re
import sys
from urllib.parse import urlsplit

import gi
gi.require_version("Gtk", "3.0")
gi.require_version("WebKit2", "4.1")
from gi.repository import GLib, Gtk, WebKit2


def origin(link):
    url = urlsplit(link)
    if (url.scheme != "https" or not url.hostname or url.username is not None
            or url.port == 0 or url.path not in ("", "/") or url.query
            or any(c.isspace() or c == "\\" for c in link)
            or (url.fragment and not re.fullmatch(r"pair=[a-zA-Z0-9_-]{43}", url.fragment))):
        raise ValueError("Invalid Hub link")
    return "https://" + url.netloc


class Console(Gtk.Window):
    def __init__(self, test):
        super().__init__(title="AgentTether")
        self.set_default_size(1120, 790)
        self.connect("destroy", Gtk.main_quit)
        self.set_icon_name("agenttether")
        data = Path(GLib.get_user_data_dir()) / "agenttether-desktop"
        data.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.saved = data / "hub"
        cookies = WebKit2.WebContext.get_default().get_cookie_manager()
        cookies.set_persistent_storage(str(data / "cookies.sqlite"), WebKit2.CookiePersistentStorage.SQLITE)
        self.hub = None
        self.view = WebKit2.WebView()
        self.view.connect("decide-policy", self.policy)
        self.view.connect("load-failed", self.failed)
        self.view.connect("load-failed-with-tls-errors", self.failed)
        layout = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        self.add(layout)
        row = Gtk.Box(spacing=8, border_width=8)
        layout.pack_start(row, False, False, 0)
        row.pack_start(Gtk.Label(label="Hub"), False, False, 0)
        self.address = Gtk.Entry()
        self.address.set_placeholder_text("Hub HTTPS address or pairing link")
        self.address.connect("activate", self.load)
        row.pack_start(self.address, True, True, 0)
        button = Gtk.Button(label="Connect")
        button.connect("clicked", self.load)
        row.pack_start(button, False, False, 0)
        self.status = Gtk.Label(label="Paste a Hub address or desktop pairing link above.")
        layout.pack_start(self.status, False, False, 0)
        layout.pack_start(self.view, True, True, 0)
        self.show_all()
        self.address.set_text("https://localhost:8443")
        if test:
            GLib.idle_add(self.destroy)
        elif self.saved.is_file():
            self.address.set_text(self.saved.read_text())
            self.load()

    def load(self, *_):
        link = self.address.get_text().strip()
        try:
            hub = origin(link)
        except ValueError:
            self.status.set_text("Enter an HTTPS origin or a valid pairing link.")
            return
        self.address.set_text(hub)
        self.saved.write_text(hub)
        self.status.set_text("")
        self.hub = urlsplit(hub)
        self.view.load_uri(link)

    def failed(self, *_):
        self.status.set_text("Connection failed. Check the Hub address, network and trusted certificate.")
        return False

    def policy(self, view, decision, kind):
        if kind not in (WebKit2.PolicyDecisionType.NAVIGATION_ACTION, WebKit2.PolicyDecisionType.NEW_WINDOW_ACTION):
            return False
        action = decision.get_navigation_action()
        uri = action.get_request().get_uri()
        if uri.startswith("https://"):
            target = urlsplit(uri)
            if (kind == WebKit2.PolicyDecisionType.NAVIGATION_ACTION and self.hub
                    and target.hostname == self.hub.hostname and (target.port or 443) == (self.hub.port or 443)):
                return False
            if action.is_user_gesture():
                Gtk.show_uri_on_window(self, uri, Gtk.get_current_event_time())
        decision.ignore()
        return True


if __name__ == "__main__":
    os.umask(0o077)
    test = "--self-test" in sys.argv
    if test:
        assert origin("https://example.org:8443/#pair=" + "a" * 43) == "https://example.org:8443"
        for invalid in ("http://host", "https://user@host", "https://host/?token=a"):
            try:
                origin(invalid)
            except ValueError:
                continue
            raise AssertionError(invalid)
    window = Console(test)
    Gtk.main()
