import AppKit
import ApplicationServices
import Foundation
func emit(_ obj:Any)->Never {
    let data=try! JSONSerialization.data(withJSONObject:obj)
    print(String(decoding:data,as:UTF8.self)); exit(0)
}
func get(_ e:AXUIElement,_ key:String)->CFTypeRef? {
    var v:CFTypeRef?
    guard AXUIElementCopyAttributeValue(e,key as CFString,&v) == .success else{return nil}
    return v
}
func str(_ e:AXUIElement,_ k:String)->String{(get(e,k) as? String) ?? ""}
let argv=CommandLine.arguments
guard AXIsProcessTrusted() else{emit(["error":"permission"])}
if argv.count<3 {emit(["ok":true])}
let ws=NSWorkspace.shared
guard let app=ws.frontmostApplication,let id=app.bundleIdentifier,id==argv[2],
    let info=CGSessionCopyCurrentDictionary() as? [String:Any],
    info["CGSSessionScreenIsLocked"] as? Bool != true,info[kCGSessionOnConsoleKey] as? Bool==true,
    CGDisplayIsAsleep(CGMainDisplayID())==0 else {emit(["error":"focus"])}
let pid=app.processIdentifier
let root=AXUIElementCreateApplication(pid)
AXUIElementSetMessagingTimeout(root,0.2)
guard let raw=get(root,"AXFocusedWindow"), CFGetTypeID(raw)==AXUIElementGetTypeID() else {emit(["error":"window"])}
let window=raw as! AXUIElement
func same()->Bool {
    guard let now=get(root,"AXFocusedWindow") else{return false}
    return ws.frontmostApplication?.processIdentifier==pid && CFEqual(now,window)
}
func frame(_ el:AXUIElement)->CGRect? {
    guard let p=get(el,"AXPosition"),let z=get(el,"AXSize"),CFGetTypeID(p)==AXValueGetTypeID(),CFGetTypeID(z)==AXValueGetTypeID() else{return nil}
    var pt=CGPoint.zero;var size=CGSize.zero
    guard AXValueGetValue(p as! AXValue,.cgPoint,&pt),AXValueGetValue(z as! AXValue,.cgSize,&size) else{return nil}
    return CGRect(origin:pt,size:size)
}
guard let rect=frame(window) else {emit(["error":"window"])}
var nodes=[(AXUIElement,String,String)](),scrolls=[(AXUIElement,CGFloat)]()
let start=Date()
var count=0
func walk(_ e:AXUIElement,_ depth:Int,_ area:CGRect){
    if depth>20 || count>=480 || nodes.count>115 || Date().timeIntervalSince(start)>1.2{return}
    count+=1
    let r=str(e,"AXRole")
    if id=="com.apple.calculator" && ["AXStaticText","AXTextField"].contains(r) {
        let v=str(e,"AXValue")
        if !v.isEmpty && v.count<65 && v.range(of:"^[0-9., +−÷×=()-]+$",options:.regularExpression) != nil {nodes.append((e,"AXDisplay",v))}
    }
    if ["AXTextArea","AXTextField","AXComboBox","AXSecureTextField"].contains(r) || str(e,"AXSubrole")=="AXSecureTextField" {return}
    var bounds=area
    if let pos=frame(e),pos.width>0 && pos.height>0 {
        if !area.intersects(pos){return}
        if r=="AXScrollArea"{bounds=area.intersection(pos);scrolls.append((e,bounds.width*bounds.height))}
    }
    if ["AXStaticText","AXHeading","AXButton","AXRadioButton","AXLink","AXCheckBox","AXTab","AXMenuButton","AXPopUpButton"].contains(r) {
        var label=str(e,"AXTitle")
        if label.isEmpty {label=str(e,"AXDescription")}
        if label.isEmpty && (r=="AXStaticText" || r=="AXHeading"){label=str(e,"AXValue")}
        label=String(label.prefix(120)).trimmingCharacters(in:.whitespacesAndNewlines)
        if !label.isEmpty{nodes.append((e,r,label))}
    }
    let children=(get(e,"AXVisibleChildren") as? [AXUIElement]) ?? (get(e,"AXChildren") as? [AXUIElement]) ?? []
    for child in children.prefix(160){walk(child,depth+1,bounds)}
}
walk(window,0,rect)
guard same() else{emit(["error":"focus"])}
if argv[1]=="read" {
    emit(["nodes":nodes.map{["role":$0.1,"name":$0.2]},"scroll":scrolls.count])
}
if ["down","up"].contains(argv[1]) {
    for (el,_) in scrolls.sorted(by:{$0.1>$1.1}) {
        guard same() else{emit(["error":"focus"])}
        if AXUIElementPerformAction(el,(argv[1]=="down" ? "AXScrollDownByPage":"AXScrollUpByPage") as CFString) == .success {emit(["ok":true])}
    }
    emit(["error":"scroll"])
}
if argv[1]=="nav", argv.count==4 {
    let ok=["显示边栏","隐藏边栏","显示侧边栏","隐藏侧边栏","放大","缩小","上一页","下一页","返回","前进","后退","上一个标签页","下一个标签页","实际大小","适合窗口","目录","缩略图","查看历史记录"]
    let matches=nodes.filter { $0.1=="AXButton" && ok.contains($0.2) && $0.2==argv[3] }
    guard matches.count==1, let rect=frame(matches[0].0),rect.width>1,rect.height>1,same() else{emit(["error":"ambiguous"])}
    var hit:AXUIElement?
    guard AXUIElementCopyElementAtPosition(root,Float(rect.midX),Float(rect.midY),&hit) == .success,let hit=hit,CFEqual(hit,matches[0].0),same() else{emit(["error":"occluded"])}
    emit(["ok":AXUIElementPerformAction(matches[0].0,"AXPress" as CFString) == .success])
}
guard argv[1]=="press", argv.count==4, id=="com.apple.calculator",["0","1","2","3","4","5","6","7","8","9","加","减","乘","除","等于","点"].contains(argv[3]) else{emit(["error":"blocked"])}
let candidates=nodes.filter{$0.1=="AXButton" && $0.2==argv[3]}
if candidates.count==1 && same(){emit(["ok":AXUIElementPerformAction(candidates[0].0,"AXPress" as CFString) == .success])}
emit(["error":"ambiguous"])
