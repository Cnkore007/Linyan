import AppKit
import ApplicationServices
import Vision

// Only volatile geometry and names from the current window. Editable fields are never indexed.
struct WindowControls {
    let pid: pid_t
    let area: CGRect
    var root: AXUIElement { AXUIElementCreateApplication(pid) }
    func attr(_ el: AXUIElement,_ name:String) -> CFTypeRef? {
        var out: CFTypeRef?
        return AXUIElementCopyAttributeValue(el,name as CFString,&out) == .success ? out : nil
    }
    func string(_ el:AXUIElement,_ key:String) -> String {
        (attr(el,key) as? String ?? "").trimmingCharacters(in:.whitespacesAndNewlines)
    }
    func bounds(_ e: AXUIElement) -> CGRect? {
        guard let p=attr(e,"AXPosition"),let z=attr(e,"AXSize"),
              CFGetTypeID(p)==AXValueGetTypeID(),CFGetTypeID(z)==AXValueGetTypeID() else{return nil}
        var pt=CGPoint.zero;var size=CGSize.zero
        guard AXValueGetValue(p as! AXValue,.cgPoint,&pt),AXValueGetValue(z as! AXValue,.cgSize,&size) else{return nil}
        return CGRect(origin:pt,size:size)
    }
    func title(_ e:AXUIElement,_ role:String)->String {
        for k in role=="AXStaticText" ? ["AXValue","AXTitle"] : ["AXTitle","AXDescription"] {
            let t=string(e,k)
            if !t.isEmpty {return t}
        }
        return ""
    }
    let roles=["AXButton","AXRadioButton","AXTab","AXLink","AXStaticText"]
    let skipped=["AXTextArea","AXSecureTextField","AXTextField","AXComboBox","AXPasswordField"]
    func list()->[[String:Any]] {
        guard AXIsProcessTrusted() else{return []}
        let app=root
        AXUIElementSetMessagingTimeout(app,0.08)
        guard let raw=attr(app,"AXFocusedWindow"),CFGetTypeID(raw)==AXUIElementGetTypeID() else{return []}
        let deadline=ProcessInfo.processInfo.systemUptime + 0.32
        var out=[[String:Any]](), count=0
        func walk(_ el:AXUIElement,_ depth:Int,_ clip:CGRect,_ row:Bool) {
            if depth>20 || count>=460 || out.count>=120 || ProcessInfo.processInfo.systemUptime>deadline{return}
            count+=1
            let role=string(el,"AXRole")
            if skipped.contains(role) || string(el,"AXSubrole")=="AXSecureTextField" {return}
            var next=clip
            if let rect=bounds(el),!rect.isEmpty {
                if !rect.intersects(clip){return}
                if role=="AXScrollArea" {next=clip.intersection(rect)}
                let center=CGPoint(x:rect.midX,y:rect.midY)
                if roles.contains(role),role != "AXStaticText" || row,clip.contains(center),
                   (attr(el,"AXEnabled") as? Bool) != false {
                    let label=title(el,role)
                    if !label.isEmpty,label.count<=42,!label.contains("\n") {
                        out.append(["label":label,"role":role,
                            "x":Int(((center.x-area.minX)*1000/area.width).rounded()),
                            "y":Int(((center.y-area.minY)*1000/area.height).rounded())])
                    }
                }
            }
            let children=(attr(el,"AXVisibleChildren") as? [AXUIElement]) ?? (attr(el,"AXChildren") as? [AXUIElement]) ?? []
            for child in children.prefix(150) {
                walk(child,depth+1,next,row || ["AXRow","AXCell","AXList","AXOutline","AXTabGroup"].contains(role))
            }
        }
        walk(raw as! AXUIElement,0,area,false)
        return out
    }
    // At dispatch the point must still resolve to the same visible, enabled, named control.
    func resolve(_ point:CGPoint,_ role:String,_ label:String)->AXUIElement? {
        let app=root
        AXUIElementSetMessagingTimeout(app,0.08)
        var hit:AXUIElement?
        guard AXUIElementCopyElementAtPosition(app,Float(point.x),Float(point.y),&hit) == .success else{return nil}
        for _ in 0..<6 {
            guard let el=hit else{return nil}
            let current=string(el,"AXRole")
            if skipped.contains(current) || current=="AXWindow" {return nil}
            if current==role && title(el,current)==label,let rect=bounds(el),rect.contains(point),
                (attr(el,"AXEnabled") as? Bool) != false {return el}
            guard let parent=attr(el,"AXParent"),CFGetTypeID(parent)==AXUIElementGetTypeID() else{return nil}
            hit=(parent as! AXUIElement)
        }
        return nil
    }
}

func readLabels(_ img:CGImage)->[[String:Any]] {
    let req=VNRecognizeTextRequest()
    req.recognitionLevel = .accurate
    req.recognitionLanguages=["zh-Hans","en-US"]
    req.usesLanguageCorrection=false
    do {try VNImageRequestHandler(cgImage:img,options:[:]).perform([req])} catch {return []}
    return (req.results ?? []).prefix(180).compactMap { line in
        guard let hit=line.topCandidates(1).first,hit.confidence>=0.28,hit.string.count<=42 else{return nil}
        let label=hit.string
        let r=line.boundingBox
        return ["label":label,"role":"ocr","confidence":hit.confidence,"x":Int((r.midX*1000).rounded()),"y":Int(((1-r.midY)*1000).rounded())]
    }
}
