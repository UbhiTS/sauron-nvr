import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

struct Camera: Identifiable, Hashable, Sendable {
    let id: String
    let name: String
    let location: String
    let online: Bool
    let recording: Bool
    let audioEnabled: Bool
    let controls: CameraCapabilities?
}

struct RecordingSpan: Identifiable, Hashable, Sendable {
    let start: Date
    let end: Date
    let isMotion: Bool
    var id: Self { self }
}

struct SauronAPI: Sendable {
    let baseURL: URL
    private let session: URLSession
    private let calendar = Calendar(identifier: .gregorian)

    // Reuse LAN connections without persisting bootstrap, cookies or credentials.
    private static let sharedSession: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.urlCache = nil
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.timeoutIntervalForRequest = 10
        config.timeoutIntervalForResource = 20
        return URLSession(configuration: config)
    }()

    init(baseURL: URL) {
        self.init(baseURL: baseURL, session: Self.sharedSession)
    }

    init(baseURL: URL, session: URLSession) {
        self.baseURL = baseURL
        self.session = session
    }

    /// Bare LAN hosts use Sauron's default port. Explicit HTTP(S) origins keep theirs.
    static func parseAddress(_ text: String) throws -> URL {
        let input = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let explicit = input.contains("://")
        guard !input.isEmpty, !input.contains(where: \.isWhitespace),
              !input.contains("\\"), !input.contains("%"),
              var parts = URLComponents(string: explicit ? input : "http://" + input),
              let scheme = parts.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let host = parts.host, !host.isEmpty,
              parts.user == nil, parts.password == nil,
              parts.query == nil, parts.fragment == nil,
              parts.path.isEmpty || parts.path == "/",
              !input.hasSuffix(":"), !input.hasSuffix(":/"),
              (1...65535).contains(parts.port ?? 8090) else { throw URLError(.badURL) }
        parts.scheme = scheme
        parts.path = ""
        if !explicit && parts.port == nil { parts.port = 8090 }
        guard let url = parts.url else { throw URLError(.badURL) }
        return url
    }

    private func endpoint(_ path: String, _ items: (String, String)...) -> URL {
        let url = baseURL.appendingPathComponent(path)
        return items.isEmpty ? url : url.appending(queryItems: items.map { URLQueryItem(name: $0.0, value: $0.1) })
    }

    private func request(_ url: URL, method: String = "GET") async throws -> (Data, HTTPURLResponse) {
        var request = URLRequest(url: url)
        request.httpMethod = method
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        if http.statusCode == 404 && method == "HEAD" { throw URLError(.fileDoesNotExist) }
        guard http.statusCode == 200 else { throw URLError(.badServerResponse) }
        return (data, http)
    }

    private struct Bootstrap: Decodable {
        struct Layout: Decodable {
            let layoutCameraSets: [String: [String]]
        }
        struct Row: Decodable {
            let id, name, location, status: String
            let recordingActive, audioEnabled: Bool
            let controls: CameraCapabilities?
        }
        let cameras: [Row]
        let layoutPrefs: Layout?
    }

    func cameras() async throws -> [Camera] {
        let (data, _) = try await request(endpoint("api/v1/bootstrap"))
        let boot = try JSONDecoder().decode(Bootstrap.self, from: data)
        let sets = boot.layoutPrefs?.layoutCameraSets ?? [:]
        // Use the largest saved wall, then append unassigned cameras in server order.
        let order = ["16", "9", "4"].compactMap { sets[$0] }.first { !$0.isEmpty } ?? []
        var byID = [String: Camera]()
        for row in boot.cameras where !row.id.isEmpty {
            byID[row.id] = Camera(id: row.id, name: row.name.isEmpty ? row.id : row.name,
                                  location: row.location, online: row.status != "offline",
                                  recording: row.recordingActive, audioEnabled: row.audioEnabled,
                                  controls: row.controls)
        }
        return (order + boot.cameras.map(\.id)).compactMap { byID.removeValue(forKey: $0) }
    }

    func snapshot(for camera: Camera, width: Int) -> URL {
        endpoint("api/stream/snapshot", ("src", camera.id), ("w", String(min(1920, max(128, width)))))
    }

    func liveURL(for camera: Camera) -> URL {
        endpoint("api/stream/hls/stream.m3u8", ("src", camera.id), ("mp4", "1"))
    }

    func liveFallbackURL(for camera: Camera) -> URL {
        endpoint("api/stream/hls/stream.m3u8", ("src", camera.id + "_sub"), ("video", "h264"))
    }

    // Go measures recording seconds from local midnight. The phone and NVR share a home time zone.
    private func dayString(_ date: Date) -> String {
        String(format: "%04d-%02d-%02d", calendar.component(.year, from: date),
               calendar.component(.month, from: date), calendar.component(.day, from: date))
    }

    private struct Timeline: Decodable {
        struct Bar: Decodable {
            let startSec, endSec: Int
        }
        struct Event: Decodable {
            let cameraId: String
            let startSec, durationSec: Int
        }
        let segments: [String: [Bar]]
        let events: [Event]
    }

    func timeline(for camera: Camera, day: Date) async throws -> [RecordingSpan] {
        // The compact endpoint fills gaps of up to 15 seconds. Keep actual coverage.
        let url = endpoint("api/v1/timeline", ("date", dayString(day)), ("cameras", camera.id))
        let (data, _) = try await request(url)
        let page = try JSONDecoder().decode(Timeline.self, from: data)
        let midnight = calendar.startOfDay(for: day)
        func instant(_ sec: Int) -> Date { midnight.addingTimeInterval(TimeInterval(sec)) }
        var spans = [RecordingSpan]()
        for bar in (page.segments[camera.id] ?? []).sorted(by: { $0.startSec < $1.startSec }) {
            guard bar.startSec >= 0, bar.endSec <= 86400, bar.startSec < bar.endSec else { continue }
            let start = instant(bar.startSec), end = instant(bar.endSec)
            if let last = spans.last, start <= last.end {
                spans[spans.count - 1] = RecordingSpan(start: last.start, end: max(end, last.end), isMotion: false)
            } else {
                spans.append(RecordingSpan(start: start, end: end, isMotion: false))
            }
        }
        var events = Set<RecordingSpan>()
        for event in page.events where event.cameraId == camera.id && (0..<86400).contains(event.startSec) {
            let duration = min(86400 - event.startSec, max(1, event.durationSec))
            events.insert(RecordingSpan(start: instant(event.startSec),
                                        end: instant(event.startSec + duration), isMotion: true))
        }
        spans.append(contentsOf: events)
        return spans.sorted {
            if $0.start != $1.start { return $0.start < $1.start }
            if $0.isMotion != $1.isMotion { return !$0.isMotion }
            return $0.end < $1.end
        }
    }

    func playback(for camera: Camera, at date: Date) -> URL {
        let seconds = Int(date.timeIntervalSince(calendar.startOfDay(for: date)))
        return endpoint("api/v1/recordings/play", ("camera", camera.id), ("date", dayString(date)),
                        ("sec", String(min(86399, seconds))), ("tier", "main"))
    }

    /// Native MP4 serves an entire segment. Reject neighboring files offered for a recording gap.
    func playbackInfo(for url: URL) async throws -> (offset: TimeInterval, duration: TimeInterval) {
        let (_, response) = try await request(url, method: "HEAD")
        func header(_ name: String) -> Int? {
            response.value(forHTTPHeaderField: "X-Sauron-\(name)-Sec").flatMap(Int.init)
        }
        guard let query = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems,
              let raw = query.first(where: { $0.name == "sec" })?.value, let target = Int(raw),
              let start = header("Segment-Start"), let end = header("Segment-End"),
              let play = header("Play-Start"), let offset = header("Seek-Offset"),
              start >= 0, start <= play, play < end else { throw URLError(.badServerResponse) }
        guard target >= start && target < end else { throw URLError(.fileDoesNotExist) }
        guard offset >= 0 && offset == target - play else { throw URLError(.badServerResponse) }
        return (TimeInterval(offset), TimeInterval(end - play))
    }
}
