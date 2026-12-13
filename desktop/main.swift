import Cocoa
import WebKit

// Keep one-time pairing codes out of preferences and the window title.
func hubURL(_ input: String) -> URL? {
    let raw = input.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let url = URL(string: raw), url.scheme?.lowercased() == "https",
          let host = url.host, !host.isEmpty, url.user == nil, url.password == nil,
          url.query == nil, url.path.isEmpty || url.path == "/",
          (1...65535).contains(url.port ?? 443),
          url.fragment == nil || url.fragment!.range(of: "^pair=[a-zA-Z0-9_-]{43}$", options: .regularExpression) != nil
    else { return nil }
    return url
}

func origin(_ url: URL) -> String {
    var parts = URLComponents(url: url, resolvingAgainstBaseURL: false)!
    parts.fragment = nil
    parts.path = ""
    return parts.string!
}

@MainActor final class Desktop: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate {
    let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1120, height: 790),
                          styleMask: [.titled, .closable, .resizable, .miniaturizable],
                          backing: .buffered, defer: false)
    let address = NSTextField()
    let browser = WKWebView()
    var hub: URL?
    let status = NSTextField(wrappingLabelWithString: "")

    func applicationDidFinishLaunching(_ note: Notification) {
        let menu = NSMenu()
        let appMenu = NSMenu()
        menu.addItem(withTitle: "", action: nil, keyEquivalent: "").submenu = appMenu
        appMenu.addItem(withTitle: "About AgentTether", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Quit AgentTether", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let edit = NSMenu(title: "Edit")
        menu.addItem(withTitle: "", action: nil, keyEquivalent: "").submenu = edit
        for (label, key) in [("Undo", "z"), ("Cut", "x"), ("Copy", "c"), ("Paste", "v"), ("Select All", "a")] {
            let action = label == "Select All" ? "selectAll:" : label.lowercased() + ":"
            edit.addItem(withTitle: label, action: Selector(action), keyEquivalent: key)
        }
        NSApp.mainMenu = menu
        window.title = "AgentTether"
        window.minSize = NSSize(width: 560, height: 420)
        window.center()
        window.setFrameAutosaveName("AgentTether")
        let root = window.contentView!
        browser.navigationDelegate = self
        browser.uiDelegate = self
        address.placeholderString = "Hub HTTPS address or pairing link"
        address.target = self
        address.action = #selector(connect)
        address.setContentHuggingPriority(.defaultLow, for: .horizontal)
        address.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let button = NSButton(title: "Connect", target: self, action: #selector(connect))
        let row = NSStackView(views: [NSTextField(labelWithString: "Hub"), address, button])
        status.textColor = .secondaryLabelColor
        status.stringValue = "Paste a Hub address or desktop pairing link above."
        for view: NSView in [row, status, browser] {
            view.translatesAutoresizingMaskIntoConstraints = false
            root.addSubview(view)
        }
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: root.leadingAnchor, constant: 14),
            row.trailingAnchor.constraint(equalTo: root.trailingAnchor, constant: -12),
            row.topAnchor.constraint(equalTo: root.topAnchor, constant: 9),
            status.topAnchor.constraint(equalTo: row.bottomAnchor, constant: 5),
            status.leadingAnchor.constraint(equalTo: row.leadingAnchor),
            status.trailingAnchor.constraint(equalTo: row.trailingAnchor),
            browser.topAnchor.constraint(equalTo: status.bottomAnchor, constant: 4),
            browser.leadingAnchor.constraint(equalTo: root.leadingAnchor),
            browser.trailingAnchor.constraint(equalTo: root.trailingAnchor),
            browser.bottomAnchor.constraint(equalTo: root.bottomAnchor)
        ])
        let saved = UserDefaults.standard.string(forKey: "hub") ?? ""
        address.stringValue = saved.isEmpty ? "https://localhost:8443" : saved
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        window.makeFirstResponder(address)
        if !saved.isEmpty { connect() }
    }

    @objc func connect() {
        guard let url = hubURL(address.stringValue) else {
            status.stringValue = "Enter an HTTPS origin or a valid pairing link."
            return
        }
        address.stringValue = origin(url)
        UserDefaults.standard.set(address.stringValue, forKey: "hub")
        status.stringValue = "Connecting…"
        hub = url
        browser.load(URLRequest(url: url))
    }

    func webView(_ view: WKWebView, didFinish navigation: WKNavigation!) {
        status.stringValue = ""
    }

    func webView(_ view: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if (error as NSError).code != NSURLErrorCancelled {
            status.stringValue = "Connection failed. Check the Hub address, network and trusted certificate."
        }
    }

    func webView(_ view: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping @MainActor @Sendable (WKNavigationActionPolicy) -> Void) {
        if action.targetFrame?.isMainFrame != false {
            guard let url = action.request.url, url.scheme == "https", url.host != nil else {
                decisionHandler(.cancel)
                return
            }
            if action.targetFrame == nil || url.host != hub?.host || (url.port ?? 443) != (hub?.port ?? 443) {
                if action.navigationType == .linkActivated { NSWorkspace.shared.open(url) }
                decisionHandler(.cancel)
                return
            }
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping @MainActor @Sendable ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.beginSheetModal(for: window) { result in completionHandler(result == .OK ? panel.urls : nil) }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

if CommandLine.arguments.contains("--self-test") {
    let link = "https://hub.example:8443/#pair=" + String(repeating: "a", count: 43)
    guard let valid = hubURL(link), origin(valid) == "https://hub.example:8443",
          hubURL("http://insecure.example") == nil, hubURL("https://host/?token=a") == nil,
          hubURL("https://user:password@host") == nil else { exit(1) }
    _ = NSApplication.shared
    let check = Desktop()
    check.browser.navigationDelegate = check
    check.window.orderOut(nil)
    exit(0)
}
let app = NSApplication.shared
let desktop = Desktop()
app.delegate = desktop
app.setActivationPolicy(.regular)
app.run()
