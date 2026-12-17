// Offline OCR helper. Keep raw output in the caller's redaction pipeline.
import Darwin
import Foundation
import ImageIO
import Vision

let maxBytes = 12 * 1024 * 1024
let maxSide = 8192
let maxPixels = 24_000_000

struct Result: Encodable {
    let file: String
    let text: String
    let status: String
}

func regular(_ info: stat) -> Bool {
    (info.st_mode & S_IFMT) == S_IFREG && info.st_nlink == 1
}

// ImageIO can decode truncated images and report just one frame for some APNGs.
func staticImage(_ data: Data, png: Bool) -> Bool {
    if !png { return data.starts(with: [255, 216, 255]) && data.suffix(2).elementsEqual([255, 217]) }
    guard data.starts(with: [137, 80, 78, 71, 13, 10, 26, 10]) else { return false }
    var offset = 8
    while offset + 12 <= data.count {
        let length = data[offset..<(offset + 4)].reduce(0) { ($0 << 8) | Int($1) }
        let tag = data[(offset + 4)..<(offset + 8)]
        if tag.elementsEqual("acTL".utf8) { return false }
        if tag.elementsEqual("IEND".utf8) { return length == 0 && offset + 12 == data.count }
        offset += length + 12
    }
    return false
}

func recognize(_ directory: Int32, _ name: String, png: Bool) -> String? {
    let fd = openat(directory, name, O_RDONLY | O_NOFOLLOW | O_CLOEXEC | O_NONBLOCK)
    guard fd >= 0 else { return nil }
    defer { close(fd) }
    var info = stat()
    guard fstat(fd, &info) == 0, regular(info), info.st_size > 0, info.st_size <= maxBytes,
          let data = try? FileHandle(fileDescriptor: fd, closeOnDealloc: false).read(upToCount: maxBytes + 1),
          data.count == info.st_size, staticImage(data, png: png)
    else { return nil }

    let options = [kCGImageSourceShouldCache: false] as CFDictionary
    guard let source = CGImageSourceCreateWithData(data as CFData, options),
          CGImageSourceGetType(source) as String? == (png ? "public.png" : "public.jpeg"),
          CGImageSourceGetCount(source) == 1, CGImageSourceGetStatus(source) == .statusComplete,
          let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, options) as? [CFString: Any],
          let w = properties[kCGImagePropertyPixelWidth] as? Int,
          let h = properties[kCGImagePropertyPixelHeight] as? Int,
          (1...maxSide).contains(w), (1...maxSide).contains(h), w * h <= maxPixels,
          let image = CGImageSourceCreateImageAtIndex(source, 0, options),
          image.width == w, image.height == h
    else { return nil }

    let orientation = CGImagePropertyOrientation(rawValue: properties[kCGImagePropertyOrientation] as? UInt32 ?? 1) ?? .up
    let request = VNRecognizeTextRequest()
    request.recognitionLevel = .accurate
    request.recognitionLanguages = ["zh-Hans", "en-US"]
    let handler = VNImageRequestHandler(cgImage: image, orientation: orientation)
    do { try handler.perform([request]) } catch { return nil }
    let text = request.results?.compactMap { $0.topCandidates(1).first?.string }.joined(separator: "\n") ?? ""
    return text.isEmpty ? nil : text
}

func run(_ path: String) throws {
    let directory = open(path, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    guard directory >= 0 else { exit(1) }
    defer { close(directory) }
    let encoder = JSONEncoder()
    for name in try FileManager.default.contentsOfDirectory(atPath: path).sorted() {
        let ext = (name as NSString).pathExtension.lowercased()
        var info = stat()
        guard ["png", "jpg", "jpeg"].contains(ext),
              fstatat(directory, name, &info, AT_SYMLINK_NOFOLLOW) == 0, regular(info) else { continue }
        try autoreleasepool {
            let text = recognize(directory, name, png: ext == "png")
            let result = Result(file: name, text: text ?? "", status: text == nil ? "failed" : "ok")
            var line = try encoder.encode(result)
            line.append(10)
            try FileHandle.standardOutput.write(contentsOf: line)
        }
    }
}

guard CommandLine.arguments.count == 2 else { exit(2) }
do { try run(CommandLine.arguments[1]) } catch { exit(1) }
