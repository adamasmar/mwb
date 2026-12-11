// Menu bar status and controls for the mwb LaunchAgent (com.mwb.agent).
// Reads ~/.local/state/mwb/status.json, which mwb keeps up to date.
import AppKit

let agentLabel = "com.mwb.agent"
let home = FileManager.default.homeDirectoryForCurrentUser
let statusURL = home.appendingPathComponent(".local/state/mwb/status.json")
let agentPlist = home.appendingPathComponent("Library/LaunchAgents/\(agentLabel).plist").path
let receivedDir = home.appendingPathComponent("Downloads/MWB")
let logPath = "/tmp/mwb.err.log"

struct LastFile: Decodable {
    let direction: String
    let name: String
    let path: String
    let at: Date
}

struct MWBStatus: Decodable {
    let pid: Int32
    let state: String
    let peer: String?
    let since: Date
    let last_file: LastFile?
}

enum Health { case connected, waiting, stopped }

func readStatus() -> MWBStatus? {
    guard let data = try? Data(contentsOf: statusURL) else { return nil }
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .custom { d in
        // Go writes nanosecond fractions, which ISO8601DateFormatter rejects.
        let s = try d.singleValueContainer().decode(String.self)
            .replacingOccurrences(of: #"\.\d+"#, with: "", options: .regularExpression)
        return ISO8601DateFormatter().date(from: s) ?? .distantPast
    }
    return try? decoder.decode(MWBStatus.self, from: data)
}

func health(_ s: MWBStatus?) -> Health {
    guard let s, s.state != "stopped", kill(s.pid, 0) == 0 else { return .stopped }
    return s.state == "connected" ? .connected : .waiting
}

@discardableResult
func launchctl(_ args: [String]) -> Int32 {
    let p = Process()
    p.executableURL = URL(fileURLWithPath: "/bin/launchctl")
    p.arguments = args
    p.standardOutput = FileHandle.nullDevice
    p.standardError = FileHandle.nullDevice
    do { try p.run() } catch { return -1 }
    p.waitUntilExit()
    return p.terminationStatus
}

let domain = "gui/\(getuid())"

func agentLoaded() -> Bool { launchctl(["print", "\(domain)/\(agentLabel)"]) == 0 }

func startAgent() {
    if agentLoaded() {
        launchctl(["kickstart", "\(domain)/\(agentLabel)"])
    } else {
        launchctl(["bootstrap", domain, agentPlist])
    }
}

// Unloading stops mwb without KeepAlive restarting it; it loads again at login.
func stopAgent() { launchctl(["bootout", "\(domain)/\(agentLabel)"]) }

func restartAgent() {
    if agentLoaded() {
        launchctl(["kickstart", "-k", "\(domain)/\(agentLabel)"])
    } else {
        startAgent()
    }
}

func timeText(_ date: Date) -> String {
    let f = DateFormatter()
    f.dateFormat = Calendar.current.isDateInToday(date) ? "h:mm a" : "MMM d, h:mm a"
    return f.string(from: date)
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    var item: NSStatusItem!
    var timer: Timer?
    var lastFilePath: String?

    func applicationDidFinishLaunching(_ notification: Notification) {
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        let menu = NSMenu()
        menu.delegate = self
        menu.autoenablesItems = false
        item.menu = menu
        refreshIcon()
        timer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in
            self?.refreshIcon()
        }
    }

    func refreshIcon() {
        let s = readStatus()
        let (symbol, tip): (String, String)
        switch health(s) {
        case .connected:
            (symbol, tip) = ("cursorarrow.rays", "MWB: connected to \(s?.peer ?? "peer")")
        case .waiting:
            (symbol, tip) = ("cursorarrow", "MWB: waiting for the Windows PC to connect")
        case .stopped:
            (symbol, tip) = ("cursorarrow.slash", "MWB: stopped")
        }
        guard let button = item.button else { return }
        let image = NSImage(systemSymbolName: symbol, accessibilityDescription: tip)
        image?.isTemplate = true
        button.image = image
        button.toolTip = tip
        button.appearsDisabled = health(s) != .connected
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        let s = readStatus()
        let h = health(s)

        func info(_ title: String) {
            let i = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            i.isEnabled = false
            menu.addItem(i)
        }
        func action(_ title: String, _ sel: Selector, key: String = "", enabled: Bool = true) {
            let i = NSMenuItem(title: title, action: sel, keyEquivalent: key)
            i.target = self
            i.isEnabled = enabled
            menu.addItem(i)
        }

        switch h {
        case .connected:
            info("Connected to \(s?.peer ?? "peer")")
            if let s { info("Since \(timeText(s.since))") }
        case .waiting:
            info("Waiting for the Windows PC to connect")
            if let s { info("Since \(timeText(s.since))") }
            info("To reconnect now, click Apply in Mouse Without Borders on the Windows PC")
        case .stopped:
            info("mwb is stopped")
        }

        menu.addItem(.separator())
        lastFilePath = nil
        if let f = s?.last_file {
            let verb = f.direction == "sent" ? "Sent" : "Received"
            let exists = FileManager.default.fileExists(atPath: f.path)
            lastFilePath = exists ? f.path : nil
            action("\(verb) \(f.name) at \(timeText(f.at))", #selector(revealLastFile), enabled: exists)
        }
        action("Open Received Files", #selector(openReceived))
        action("Show Log", #selector(showLog))

        menu.addItem(.separator())
        if h == .stopped {
            action("Start mwb", #selector(start))
        } else {
            action("Restart mwb", #selector(restart))
            action("Stop mwb", #selector(stop))
        }

        menu.addItem(.separator())
        action("Hide Icon (keep mwb running)", #selector(hideIcon))
        action("Quit mwb", #selector(quitAll), key: "q")
    }

    @objc func revealLastFile() {
        if let p = lastFilePath { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: p)]) }
    }

    @objc func openReceived() {
        try? FileManager.default.createDirectory(at: receivedDir, withIntermediateDirectories: true)
        NSWorkspace.shared.open(receivedDir)
    }

    @objc func showLog() {
        NSWorkspace.shared.open([URL(fileURLWithPath: logPath)],
                                withApplicationAt: URL(fileURLWithPath: "/System/Applications/Utilities/Console.app"),
                                configuration: NSWorkspace.OpenConfiguration())
    }

    @objc func start() { startAgent(); refreshSoon() }
    @objc func stop() { stopAgent(); refreshSoon() }
    @objc func restart() { restartAgent(); refreshSoon() }

    @objc func hideIcon() { NSApp.terminate(nil) }

    @objc func quitAll() {
        stopAgent()
        NSApp.terminate(nil)
    }

    func refreshSoon() {
        refreshIcon()
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { [weak self] in self?.refreshIcon() }
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
