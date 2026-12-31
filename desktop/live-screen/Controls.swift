import AppKit
import ApplicationServices
import Vision

// Window metadata includes labels and geometry. Editable values stay inside the native action helper.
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
    let editableRoles = ["AXTextArea", "AXTextField", "AXSearchField"]
    let protectedLabel = "密码|验证码|令牌|密钥|银行卡|password|passcode|token|one.time|secret|credit.card"

    func canEdit(_ e: AXUIElement, _ role: String) -> Bool {
        guard editableRoles.contains(role),
              !string(e, "AXSubrole").localizedCaseInsensitiveContains("secure"),
              (attr(e, "AXEnabled") as? Bool) != false else { return false }
        let hints = ["AXTitle", "AXDescription", "AXPlaceholderValue", "AXHelp"]
        return !hints.contains { string(e, $0).range(of: protectedLabel, options: [.regularExpression, .caseInsensitive]) != nil }
    }

    func title(_ e:AXUIElement,_ role:String)->String {
        let keys = role == "AXStaticText" ? ["AXValue", "AXTitle"] : ["AXTitle", "AXDescription", "AXPlaceholderValue"]
        for k in keys {
            let t=string(e,k)
            if !t.isEmpty {return t}
        }
        return ""
    }
    let roles=["AXButton","AXRadioButton","AXTab","AXLink","AXStaticText"]
    let skipped=["AXSecureTextField","AXComboBox","AXPasswordField"]

    func focusedEditor() -> (element: AXUIElement, bounds: CGRect, label: String)? {
        guard AXIsProcessTrusted() else { return nil }
        let app = root
        AXUIElementSetMessagingTimeout(app, 0.12)
        guard let focused = attr(app, "AXFocusedUIElement"), CFGetTypeID(focused) == AXUIElementGetTypeID(),
              let window = attr(app, "AXFocusedWindow"), CFGetTypeID(window) == AXUIElementGetTypeID() else { return nil }
        let element = focused as! AXUIElement
        let role = string(element, "AXRole")
        guard canEdit(element, role),
              let owner = attr(element, "AXWindow"), CFEqual(owner, window),
              let rect = bounds(element)?.intersection(area), !rect.isNull, !rect.isEmpty else { return nil }
        return (element, rect, title(element, role))
    }

    func selection(_ e: AXUIElement) -> CFRange? {
        guard let raw = attr(e, "AXSelectedTextRange"), CFGetTypeID(raw) == AXValueGetTypeID() else { return nil }
        var range = CFRange()
        return AXValueGetValue(raw as! AXValue, .cfRange, &range) ? range : nil
    }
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
            let editable = editableRoles.contains(role)
            if skipped.contains(role) || (editable && !canEdit(el, role)) {return}
            var next=clip
            if let rect=bounds(el),!rect.isEmpty {
                if !rect.intersects(clip){return}
                if role=="AXScrollArea" {next=clip.intersection(rect)}
                let center=CGPoint(x:rect.midX,y:rect.midY)
                if roles.contains(role) || editable,role != "AXStaticText" || row,clip.contains(center),
                   (attr(el,"AXEnabled") as? Bool) != false {
                    let label=title(el,role)
                    if !label.isEmpty,label.count<=42,!label.contains("\n") {
                        out.append(["label":label,"role":role,
                            "x":Int(((center.x-area.minX)*1000/area.width).rounded()),
                            "y":Int(((center.y-area.minY)*1000/area.height).rounded())])
                    }
                }
            }
            if editable { return }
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
            if skipped.contains(current) || current=="AXWindow" ||
                (editableRoles.contains(current) && !canEdit(el, current)) {return nil}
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
