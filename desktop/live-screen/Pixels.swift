import Foundation
import AppKit
import ScreenCaptureKit
import CryptoKit
func emit(_ x:[String:Any])->Never {
 print(String(decoding:try! JSONSerialization.data(withJSONObject:x),as:UTF8.self));exit(0)
}
func stop(_ s:String)->Never {emit(["error":s])}
func windows()->[[String:Any]] {
 (CGWindowListCopyWindowInfo([.optionOnScreenOnly,.excludeDesktopElements],kCGNullWindowID) as? [[String:Any]]) ?? []
}
func rect(_ w:[String:Any])->CGRect{
 guard let r=w["kCGWindowBounds"] as? [String:CGFloat] else{return .zero}
 return CGRect(x:r["X"] ?? 0,y:r["Y"] ?? 0,width:r["Width"] ?? 0,height:r["Height"] ?? 0)
}
@main struct Pixels {
 @MainActor static func main() async {
 let args=CommandLine.arguments
 if args.count==2 && args[1]=="ocr" {
    let data=FileHandle.standardInput.readDataToEndOfFile()
    guard let img=NSBitmapImageRep(data:data)?.cgImage else{stop("image")}
    emit(["items":readLabels(img)])
 }
 if args.count==2 && args[1]=="permissions"{
    emit(["capture":CGPreflightScreenCaptureAccess(),"pointer":CGPreflightPostEventAccess()])
 }
 guard args.count>=3,CGPreflightScreenCaptureAccess() else{stop("capture")}
 let op=args[1], bundle=args[2]
 guard let app=NSWorkspace.shared.frontmostApplication,app.bundleIdentifier==bundle else{stop("focus")}
 let pid=app.processIdentifier
 func focused()->[String:Any] {
    guard let info=CGSessionCopyCurrentDictionary() as? [String:Any],
       info["CGSSessionScreenIsLocked"] as? Bool != true, info[kCGSessionOnConsoleKey] as? Bool==true,
       CGDisplayIsAsleep(CGMainDisplayID())==0, NSWorkspace.shared.frontmostApplication?.processIdentifier==pid,
       let first=windows().first(where:{($0["kCGWindowLayer"] as? Int)==0 && ($0["kCGWindowOwnerPID"] as? Int32)==pid && rect($0).width>80 && rect($0).height>70}) else{stop("focus")}
    return first
 }
 let first=focused(),box=rect(first)
 guard let id=first["kCGWindowNumber"] as? UInt32 else { stop("window") }
 if (first["kCGWindowName"] as? String ?? "").contains("灵衍 · 实时看屏"){stop("self")}
 let offset:CGFloat=["com.google.Chrome","com.apple.Safari","org.mozilla.firefox","com.microsoft.edgemac"].contains(bundle) ? 118 : 0
 let content=CGRect(x:box.minX,y:box.minY+offset,width:box.width,height:box.height-offset)
 guard content.height>=90 else{stop("window")}
 func same() {
    let now=focused()
    if (now["kCGWindowName"] as? String ?? "").contains("灵衍 · 实时看屏"){stop("self")}
    guard now["kCGWindowNumber"] as? UInt32==id,rect(now)==box else{stop("changed")}
 }
 func checkPoint(_ pt:CGPoint){
    same()
    guard CGPreflightPostEventAccess(),content.insetBy(dx:6,dy:6).contains(pt),(pt.y>=box.minY+40 || pt.x>=box.minX+100) else{stop("point")}
    for w in windows() where rect(w).contains(pt) && (w["kCGWindowAlpha"] as? Double ?? 1)>0 {
        if w["kCGWindowNumber"] as? UInt32==id{return}
        if w["kCGWindowLayer"] as? Int == 20,let owner=w["kCGWindowOwnerPID"] as? Int32,
           NSRunningApplication(processIdentifier:owner)?.bundleIdentifier=="com.apple.dock",
           rect(w)==CGDisplayBounds(CGMainDisplayID()){continue}
        if (w["kCGWindowLayer"] as? Int ?? 0)<1000 {stop("covered")}
    }
    stop("covered")
 }
 let key="\(pid)-\(id)-\(box.origin.x)-\(box.origin.y)-\(box.width)-\(box.height)"
 if op=="scroll",args.count==5,args[3]==key,["1","-1"].contains(args[4]){
    let pt=CGPoint(x:content.midX,y:content.midY)
    try? await Task.sleep(nanoseconds:15_000_000)
    checkPoint(pt)
    guard let event=CGEvent(scrollWheelEvent2Source:nil,units:.pixel,wheelCount:1,wheel1:args[4]=="1" ? -160 : 160,wheel2:0,wheel3:0) else{stop("scroll")}
    event.location=pt;event.post(tap:.cghidEventTap);emit(["ok":true])
 }
 let controls=WindowControls(pid:pid,area:content)
 if op=="catalog" {
    let items=controls.list()
    same()
    emit(["key":key,"items":items])
 }
 if op=="check"{emit(["key":key])}
 do {
    let list=try await SCShareableContent.excludingDesktopWindows(true,onScreenWindowsOnly:true)
    guard let win=list.windows.first(where:{$0.windowID==id && $0.isOnScreen && $0.owningApplication?.processID==pid}) else{stop("window")}
    let conf=SCStreamConfiguration()
    let scale=min(2,1344/max(box.width,box.height))
    conf.width=Int(box.width*scale);conf.height=Int(box.height*scale);conf.showsCursor=false;conf.ignoreShadowsSingleWindow=true
    if op=="surface" {
        guard CGPreflightPostEventAccess() else{stop("point")}
        let src=CGEventSource(stateID:.hidSystemState)
        var previous=CGEvent(source:nil)?.location
        src?.userData=0x4C594E
        var dispatched:UInt64=0
        var route=""
        var clicks=CGEventSource.counterForEventType(.combinedSessionState,eventType:.leftMouseDown)
        let lastCheck=ProcessInfo.processInfo.systemUptime
        func crop(_ img:CGImage)->CGImage {
            let cut=Int(offset*CGFloat(img.height)/box.height)
            guard let out=img.cropping(to:CGRect(x:0,y:cut,width:img.width,height:img.height-cut)) else{stop("image")}
            return out
        }
        func guardInput(){
            same()
            if let p=previous,let current=CGEvent(source:nil)?.location,hypot(p.x-current.x,p.y-current.y)>6 {stop("takeover")}
            if CGEventSource.counterForEventType(.combinedSessionState,eventType:.leftMouseDown) != clicks {stop("takeover")}
            if CGEventSource.secondsSinceLastEventType(.combinedSessionState,eventType:.rightMouseDown)<ProcessInfo.processInfo.systemUptime-lastCheck {stop("takeover")}
            if CGEventSource.buttonState(.combinedSessionState,button:.left) || CGEventSource.secondsSinceLastEventType(.combinedSessionState,eventType:.keyDown)<ProcessInfo.processInfo.systemUptime-lastCheck {stop("takeover")}
        }
        func cancelled()->Bool {
            var pending=pollfd(fd:STDIN_FILENO,events:Int16(POLLIN),revents:0)
            return poll(&pending,1,0) != 0
        }
        func sendFrame(_ img:CGImage){
            guard let data=NSBitmapImageRep(cgImage:img).representation(using:.jpeg,properties:[.compressionFactor:0.87]) else{stop("image")}
            let obj:[String:Any]=["sent":dispatched,"route":route,"key":key,"image":data.base64EncodedString(),"w":img.width,"h":img.height]
            print(String(decoding:try! JSONSerialization.data(withJSONObject:obj),as:UTF8.self));fflush(stdout)
        }
        let filter=SCContentFilter(desktopIndependentWindow:win)
        var last=crop(try await SCScreenshotManager.captureImage(contentFilter:filter,configuration:conf))
        for _ in 0..<64 {
            guardInput()
            sendFrame(last)
            dispatched=0;route=""
            guard let line=readLine() else{return}
            guardInput()
            if line=="up" || line=="down" {
                let pt=CGPoint(x:content.midX,y:content.midY)
                checkPoint(pt)
                guard let event=CGEvent(scrollWheelEvent2Source:nil,units:.pixel,wheelCount:1,wheel1:line=="down" ? -390 : 390,wheel2:0,wheel3:0) else{stop("scroll")}
                guardInput()
                CGEvent(mouseEventSource:src,mouseType:.mouseMoved,mouseCursorPosition:pt,mouseButton:.left)?.post(tap:.cghidEventTap)
                previous=pt
                usleep(24000)
                guardInput();checkPoint(pt)
                if cancelled() {return}
                event.location=pt
                dispatched=DispatchTime.now().uptimeNanoseconds;route="scroll"
                event.post(tap:.cghidEventTap)
                usleep(160000)
            }
            if ["see","up","down"].contains(line){
                last=crop(try await SCScreenshotManager.captureImage(contentFilter:filter,configuration:conf))
                continue
            }
            let fields=line.split(separator:" ")
            let parts=fields.prefix(2).compactMap{Double($0)}
            guard fields.count==2 || fields.count==4 else{stop("point")}
            guard parts.count==2,parts[0]>0,parts[0]<1000,parts[1]>0,parts[1]<1000 else{stop("point")}
            let x=parts[0]/1000,y=parts[1]/1000
            let pt=CGPoint(x:content.minX+content.width*x,y:content.minY+content.height*y)
            guardInput();checkPoint(pt)
            let fresh=crop(try await SCScreenshotManager.captureImage(contentFilter:filter,configuration:conf))
            func sample(_ image:CGImage)->[UInt8] {
                let r=CGRect(x:Double(image.width)*x-30,y:Double(image.height)*y-30,width:60,height:60)
                guard let fragment=image.cropping(to:r),let ctx=CGContext(data:nil,width:30,height:30,bitsPerComponent:8,bytesPerRow:30,space:CGColorSpaceCreateDeviceGray(),bitmapInfo:0) else{stop("image")}
                ctx.draw(fragment,in:CGRect(x:0,y:0,width:30,height:30))
                return Array(Data(bytes:ctx.data!,count:900))
            }
            let diff=zip(sample(fresh),sample(last)).filter{abs(Int($0.0)-Int($0.1))>14}.count
            guard diff<=6 else{stop("pixel")}
            route="screen"
            if fields.count==4 {
                let role=String(fields[2])
                guard let data=Data(base64Encoded:String(fields[3])),let label=String(data:data,encoding:.utf8),
                      let el=controls.resolve(pt,role,label) else{stop("stale")}
                route="ax-point"
                var names:CFArray?
                if role != "AXStaticText",AXUIElementCopyActionNames(el,&names) == .success,
                   (names as? [String] ?? []).contains("AXPress") {
                    AXUIElementSetMessagingTimeout(el,0.35)
                    guardInput();checkPoint(pt)
                    if cancelled(){return}
                    dispatched=DispatchTime.now().uptimeNanoseconds
                    let result=AXUIElementPerformAction(el,"AXPress" as CFString)
                    // A timeout may mean the action has already landed. Never replay it.
                    guard result == .success || result == .cannotComplete else{stop("press")}
                    route="ax-press"
                    usleep(65000)
                    guardInput()
                    last=crop(try await SCScreenshotManager.captureImage(contentFilter:filter,configuration:conf))
                    continue
                }
            }
            guardInput()
            CGEvent(mouseEventSource:src,mouseType:.mouseMoved,mouseCursorPosition:pt,mouseButton:.left)?.post(tap:.cghidEventTap)
            previous=pt
            usleep(24000)
            let down=CGEvent(mouseEventSource:src,mouseType:.leftMouseDown,mouseCursorPosition:pt,mouseButton:.left)!
            let up=CGEvent(mouseEventSource:src,mouseType:.leftMouseUp,mouseCursorPosition:pt,mouseButton:.left)!
            down.setIntegerValueField(.mouseEventClickState,value:1)
            up.setIntegerValueField(.mouseEventClickState,value:1)
            guardInput();checkPoint(pt)
            if cancelled() {return}
            dispatched=DispatchTime.now().uptimeNanoseconds
            down.post(tap:.cghidEventTap)
            usleep(41000)
            up.timestamp=DispatchTime.now().uptimeNanoseconds
            up.post(tap:.cghidEventTap)
            usleep(65000)
            let nowClicks=CGEventSource.counterForEventType(.combinedSessionState,eventType:.leftMouseDown)
            if nowClicks &- clicks > 1 {stop("takeover")}
            clicks=nowClicks
            guardInput()
            last=crop(try await SCScreenshotManager.captureImage(contentFilter:filter,configuration:conf))
        }
        return
    }
    let pic=try await SCScreenshotManager.captureImage(contentFilter:SCContentFilter(desktopIndependentWindow:win),configuration:conf)
    same()
    let cut=Int(offset*CGFloat(pic.height)/box.height)
    guard let cropped=pic.cropping(to:CGRect(x:0,y:cut,width:pic.width,height:pic.height-cut)),
       let data=NSBitmapImageRep(cgImage:cropped).representation(using:.jpeg,properties:[.compressionFactor:0.84]) else{stop("image")}
    let hash=Data(SHA256.hash(data:data)).base64EncodedString()
    if op=="see" {emit(["image":data.base64EncodedString(),"hash":hash,"key":key,"w":cropped.width,"h":cropped.height])}
    guard ["mark","click"].contains(op),args.count==7,args[3]==key,let x=Double(args[5]),let y=Double(args[6]),x>0,x<1000,y>0,y<1000 else{stop("changed")}
    let area=CGRect(x:Double(cropped.width)*x/1000-88,y:Double(cropped.height)*y/1000-50,width:176,height:100)
    guard let portion=cropped.cropping(to:area),let bitmap=CGContext(data:nil,width:portion.width,height:portion.height,bitsPerComponent:8,bytesPerRow:4*portion.width,space:CGColorSpaceCreateDeviceRGB(),bitmapInfo:CGImageAlphaInfo.premultipliedLast.rawValue) else{stop("changed")}
    bitmap.draw(portion,in:CGRect(x:0,y:0,width:portion.width,height:portion.height))
    let png=Data(bytes:bitmap.data!,count:4*portion.width*portion.height)
    var luminance=[UInt8]()
    for n in stride(from:0,to:png.count,by:4) {
        luminance.append(UInt8((Int(png[n])+2*Int(png[n+1])+Int(png[n+2]))/4))
    }
    if op=="mark"{emit(["key":key,"image":data.base64EncodedString(),"target":Data(luminance).base64EncodedString()])}
    guard let ref=Data(base64Encoded:FileHandle.standardInput.readDataToEndOfFile()),ref.count==luminance.count else{stop("pixel")}
    let counts=zip(ref,luminance).filter{abs(Int($0.0)-Int($0.1))>10}.count
    guard counts<=2 else{stop("pixel")}
    let point=CGPoint(x:content.minX+content.width*x/1000,y:content.minY+content.height*y/1000)
    guard let a=CGEvent(mouseEventSource:nil,mouseType:.leftMouseDown,mouseCursorPosition:point,mouseButton:.left),
          let b=CGEvent(mouseEventSource:nil,mouseType:.leftMouseUp,mouseCursorPosition:point,mouseButton:.left) else{stop("event")}
    checkPoint(point)
    do {
        let src=CGEventSource(stateID:.hidSystemState)
        CGEvent(mouseEventSource:src,mouseType:.mouseMoved,mouseCursorPosition:point,mouseButton:.left)?.post(tap:.cghidEventTap)
        usleep(32000)
        checkPoint(point)
        a.setIntegerValueField(.mouseEventClickState,value:1)
        b.setIntegerValueField(.mouseEventClickState,value:1)
        a.post(tap:.cghidEventTap)
        usleep(56000)
        b.timestamp=DispatchTime.now().uptimeNanoseconds
        b.post(tap:.cghidEventTap)
    }
    emit(["ok":true])
 } catch {stop("capture")}
 }
}
