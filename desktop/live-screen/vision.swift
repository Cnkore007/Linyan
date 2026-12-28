import AppKit
import ScreenCaptureKit
import Vision
import ApplicationServices
func out(_ v:Any)->Never{
 print(String(decoding:try! JSONSerialization.data(withJSONObject:v),as:UTF8.self));exit(0)
}
@main struct Reader{
 @MainActor static func main() async {
  guard CommandLine.arguments.count==2, CGPreflightScreenCaptureAccess(),AXIsProcessTrusted() else{out(["error":"permission"])}
  guard let app=NSWorkspace.shared.frontmostApplication, app.bundleIdentifier==CommandLine.arguments[1] else{out(["error":"focus"])}
  let pid=app.processIdentifier
  let root=AXUIElementCreateApplication(pid)
  func get(_ el:AXUIElement,_ name:String)->CFTypeRef?{
    var obj:CFTypeRef?
    guard AXUIElementCopyAttributeValue(el,name as CFString,&obj) == .success else{return nil}
    return obj
  }
  func focused()->CGRect? {
    guard NSWorkspace.shared.frontmostApplication?.processIdentifier==pid,
      let session=CGSessionCopyCurrentDictionary() as? [String:Any],session["CGSSessionScreenIsLocked"] as? Bool != true,
      session[kCGSessionOnConsoleKey] as? Bool==true,CGDisplayIsAsleep(CGMainDisplayID())==0,
      let w=get(root,"AXFocusedWindow"),CFGetTypeID(w)==AXUIElementGetTypeID() else{return nil}
    if let el=get(root,"AXFocusedUIElement"),CFGetTypeID(el)==AXUIElementGetTypeID(),
       (get(el as! AXUIElement,"AXSubrole") as? String)=="AXSecureTextField"{return nil}
    let win=w as! AXUIElement
    guard let a=get(win,"AXPosition"),let b=get(win,"AXSize"),CFGetTypeID(a)==AXValueGetTypeID(),CFGetTypeID(b)==AXValueGetTypeID() else{return nil}
    var p=CGPoint.zero;var s=CGSize.zero
    guard AXValueGetValue(a as! AXValue,.cgPoint,&p),AXValueGetValue(b as! AXValue,.cgSize,&s) else{return nil}
    return CGRect(origin:p,size:s)
  }
  do {
    let c=try await SCShareableContent.excludingDesktopWindows(true,onScreenWindowsOnly:true)
    guard let rect=focused() else{out(["error":"focus"])}
    let targets=c.windows.filter{$0.owningApplication?.processID==pid && $0.windowLayer==0 && $0.isOnScreen && abs($0.frame.minX-rect.minX)<3 && abs($0.frame.minY-rect.minY)<3 && abs($0.frame.width-rect.width)<3 && abs($0.frame.height-rect.height)<3}
    guard targets.count==1 else{out(["error":"ambiguous"])}
    let f=SCContentFilter(desktopIndependentWindow:targets[0])
    let cfg=SCStreamConfiguration()
    let factor=min(2,2200/max(rect.width,rect.height))
    cfg.width=Int(factor*rect.width);cfg.height=Int(factor*rect.height);cfg.showsCursor=false;cfg.ignoreShadowsSingleWindow=true
    let pic=try await SCScreenshotManager.captureImage(contentFilter:f,configuration:cfg)
    guard focused()==rect else{out(["error":"focus"])}
    let r=VNRecognizeTextRequest()
    r.recognitionLanguages=["zh-Hans","en-US"];r.recognitionLevel = .accurate
    try VNImageRequestHandler(cgImage:pic,options:[:]).perform([r])
    guard focused()==rect else{out(["error":"focus"])}
    let lines=(r.results ?? []).prefix(90).compactMap{$0.topCandidates(1).first}.filter{$0.confidence>0.46}.map{String($0.string.prefix(85))}
    out(["lines":lines])
  } catch {out(["error":"capture"])}
 }
}
