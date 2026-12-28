import AppKit
let fm=FileManager.default
let ws=NSWorkspace.shared
let roots=["/Applications","/System/Applications",NSHomeDirectory()+"/Applications"]
var paths=["/System/Cryptexes/App/System/Applications/Safari.app","/System/Library/CoreServices/Finder.app"]
for dir in roots {
    guard let iter=fm.enumerator(at: URL(fileURLWithPath:dir),includingPropertiesForKeys:[.isPackageKey,.isSymbolicLinkKey],options:[.skipsHiddenFiles,.skipsPackageDescendants]) else {continue}
    for case let f as URL in iter {
        if (try? f.resourceValues(forKeys:[.isSymbolicLinkKey]).isSymbolicLink)==true {iter.skipDescendants();continue}
        if f.pathExtension.lowercased()=="app" { paths.append(f.path);iter.skipDescendants() }
    }
}
var results=[[String:Any]]()
for path in Set(paths).sorted(){
    guard let b=Bundle(path:path),let id=b.bundleIdentifier else{continue}
    let name = (path as NSString).lastPathComponent.replacingOccurrences(of:".app",with:"")
    let shown=fm.displayName(atPath:path).replacingOccurrences(of:".app",with:"")
    let exe=b.executableURL?.path ?? ""
    let match=ws.urlForApplication(withBundleIdentifier:id)?.standardizedFileURL.path
    let agent=(b.object(forInfoDictionaryKey:"LSUIElement") as? NSNumber)?.boolValue == true || (b.object(forInfoDictionaryKey:"LSBackgroundOnly") as? NSNumber)?.boolValue == true
    results.append(["name":name,"display":shown,"id":id,"path":path,"registered":match != nil,"match":match==path,"agent":agent,"executable":fm.isExecutableFile(atPath:exe)])
}
try JSONSerialization.data(withJSONObject:results,options:[.prettyPrinted,.sortedKeys]).write(to:URL(fileURLWithPath:"apps.json"), options:.atomic)
