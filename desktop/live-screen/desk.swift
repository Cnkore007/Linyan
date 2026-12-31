import AppKit
import CoreGraphics
import Carbon
let ws = NSWorkspace.shared
let args=CommandLine.arguments
struct App: Decodable {let id:String;let path:String;let executable:Bool;let registered:Bool}
func report(_ s:String)->Never{print(s);exit(0)}
func front()->String{ws.frontmostApplication?.bundleIdentifier ?? "none"}
func usable()->Bool{
    guard let info=CGSessionCopyCurrentDictionary() as? [String:Any],
          info["CGSSessionScreenIsLocked"] as? Bool != true,info[kCGSessionOnConsoleKey] as? Bool==true else{return false}
    return CGDisplayIsAsleep(CGMainDisplayID())==0
}
guard args.count>=2,usable() else{report("locked")}
if args[1]=="state"{report(IsSecureEventInputEnabled() ? "secure" : front())}
let search = args[1] == "search"
let handoff = args[1] == "switch" || search
guard args.count == (handoff ? 6 : 4), let data=try? Data(contentsOf:URL(fileURLWithPath:"apps.json")),let entries=try? JSONDecoder().decode([App].self,from:data),
      let entry=entries.first(where:{$0.id==args[2]}),entry.executable,entry.registered else{report("blocked")}
let url=URL(fileURLWithPath:entry.path)
guard let b=Bundle(url:url),b.bundleIdentifier==entry.id,let exe=b.executableURL,
      FileManager.default.isExecutableFile(atPath:exe.path),
      let handler=ws.urlForApplication(withBundleIdentifier:entry.id),
      handler.resolvingSymlinksInPath().standardizedFileURL.path==url.resolvingSymlinksInPath().standardizedFileURL.path else{report("mismatch")}
if args[1]=="check"{report("valid")}
guard front()==args[3] else{report("blocked")}
if args[1]=="hide"{
    guard entry.id==args[3],entry.id != "com.google.Chrome",let app=ws.frontmostApplication,app.bundleIdentifier==entry.id else{report("blocked")}
    _=app.hide()
    for _ in 0..<25{
        RunLoop.current.run(until:Date(timeIntervalSinceNow:0.025))
        if app.isHidden{report("hidden")}
    }
    report("unknown")
}
guard args[1]=="activate" || handoff else{report("blocked")}
let started = handoff ? Double(args[5]) : nil
func canSwitch() -> Bool {
    guard usable(), !IsSecureEventInputEnabled(), let started, started.isFinite else { return false }
    let elapsed = ProcessInfo.processInfo.systemUptime - started
    guard elapsed >= 0, elapsed < 5 else { return false }
    let events: [CGEventType] = [.keyDown, .keyUp, .flagsChanged, .mouseMoved, .leftMouseDown,
                                 .rightMouseDown, .otherMouseDown, .scrollWheel]
    return events.allSatisfy { CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: $0) >= elapsed } &&
        [.left, .right, .center].allSatisfy { !CGEventSource.buttonState(.combinedSessionState, button: $0) }
}
func sourceWindowMatches(_ key: String) -> Bool {
    guard key != "-" else { return true }
    guard let pid = ws.frontmostApplication?.processIdentifier,
          let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String:Any]] else { return false }
    for window in windows where (window["kCGWindowLayer"] as? Int) == 0 && (window["kCGWindowOwnerPID"] as? Int32) == pid {
        guard let rect = window["kCGWindowBounds"] as? [String:CGFloat],
              let x = rect["X"], let y = rect["Y"], let w = rect["Width"], let h = rect["Height"],
              w > 80, h > 70, let id = window["kCGWindowNumber"] as? UInt32 else { continue }
        return key == "\(pid)-\(id)-\(x)-\(y)-\(w)-\(h)"
    }
    return false
}
if handoff && (!sourceWindowMatches(args[4]) || !canSwitch() || front() != args[3]) { report("blocked") }
if !search && front()==entry.id {report(handoff ? "active" : "current")}
let conf=NSWorkspace.OpenConfiguration()
conf.activates=true
var result="unknown"
if search {
    let data = FileHandle.standardInput.readData(ofLength: 385)
    let unreserved = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~")
    guard entry.id == "com.google.Chrome", (1...384).contains(data.count),
          let query = String(data: data, encoding: .utf8),
          query.rangeOfCharacter(from: .controlCharacters) == nil,
          let encoded = query.addingPercentEncoding(withAllowedCharacters: unreserved),
          let target = URL(string: "https://www.google.com/search?q=" + encoded),
          canSwitch(), sourceWindowMatches(args[4]), front() == args[3] else { report("blocked") }
    ws.open([target], withApplicationAt:url, configuration:conf) { app,err in
        if err == nil && app?.bundleIdentifier == entry.id { result = "opened" }
    }
} else {
    ws.openApplication(at:url,configuration:conf){ app,err in
        if err==nil && app?.bundleIdentifier==entry.id {result="opened"}
    }
}
for _ in 0..<80 {
    RunLoop.current.run(until:Date(timeIntervalSinceNow:0.025))
    let current = front()
    if handoff && (!canSwitch() || (current != args[3] && current != entry.id)) { report("blocked") }
    if current==entry.id && (!search || result=="opened") {report(search ? "opened" : "active")}
}
report(result)
