import AppKit
import CoreGraphics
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
if args[1]=="state"{report(front())}
guard args.count==4, let data=try? Data(contentsOf:URL(fileURLWithPath:"apps.json")),let entries=try? JSONDecoder().decode([App].self,from:data),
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
guard args[1]=="activate" else{report("blocked")}
if front()==entry.id {report("current")}
let conf=NSWorkspace.OpenConfiguration()
conf.activates=true
var result="unknown"
ws.openApplication(at:url,configuration:conf){ app,err in
    if err==nil && app?.bundleIdentifier==entry.id {result="opened"}
}
for _ in 0..<80 {
    RunLoop.current.run(until:Date(timeIntervalSinceNow:0.025))
    if front()==entry.id {report("active")}
}
report(result)
