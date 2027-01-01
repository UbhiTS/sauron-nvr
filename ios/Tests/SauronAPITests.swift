import Foundation
#if canImport(AVFoundation)
import AVFoundation
#endif
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
import XCTest
@testable import Sauron

final class SauronAPITests: XCTestCase {
    private let camera = Camera(id: "cam-1", name: "View", location: "Zone",
                                online: true, recording: true, audioEnabled: true,
                                controls: CameraCapabilities(talk: true, light: true, siren: true))
    private let day = Calendar(identifier: .gregorian).date(from: DateComponents(year: 2026, month: 2, day: 3))!
    private let api: SauronAPI = {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [FixtureProtocol.self]
        return SauronAPI(baseURL: URL(string: "http://recorder.invalid:8090")!,
                         session: URLSession(configuration: config))
    }()

    func testIndoorControls() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [FixtureProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let base = URL(string: "http://recorder.invalid:8090")!
        let controls = try CameraControlAPI(baseURL: base, cameraID: camera.id, session: session)
        let features = try await controls.capabilities()
        XCTAssertTrue(features.talk && features.supports(.light) && features.supports(.siren))
        XCTAssertEqual(try controls.talkURL().absoluteString, "ws://recorder.invalid:8090/api/v1/cameras/cam-1/talk")
        let secure = try CameraControlAPI(baseURL: URL(string: "https://recorder.invalid")!,
                                          cameraID: camera.id, session: session)
        XCTAssertEqual(try secure.talkURL().scheme, "wss")
        try await controls.deterrence(.light, active: false)
        do {
            try await controls.deterrence(.siren, active: false)
            XCTFail("Accepted a response for the wrong output")
        } catch let error as URLError {
            XCTAssertEqual(error.code, .badServerResponse)
        }
        for id in ["", "..", "a/b", "a%2fb", "a#b", "a?b"] {
            XCTAssertThrowsError(try CameraControlAPI(baseURL: base, cameraID: id, session: session))
        }
    }

    #if canImport(SwiftUI)
    @MainActor
    func testDeviceAudioAndCameraSupportAreIndependent() async {
        var audio = CameraAudio()
        audio.open(camera)
        XCTAssertFalse(audio.canListen)
        XCTAssertFalse(audio.enabled)
        audio.hasOutput = true
        XCTAssertTrue(audio.enabled)
        audio.muted = true
        audio.hasOutput = false
        XCTAssertFalse(audio.canListen)
        audio.hasOutput = true
        XCTAssertTrue(audio.canListen)
        XCTAssertFalse(audio.enabled)
        audio.available = false
        XCTAssertFalse(audio.canListen)

        let controls = CameraControls()
        let base = URL(string: "http://recorder.invalid:8090")!
        await controls.load(baseURL: base, cameraID: camera.id, advertised: camera.controls)
        controls.refreshMicrophone(input: true, permission: .undetermined)
        XCTAssertTrue(controls.canTalk)
        XCTAssertEqual(controls.voice, .idle)
        controls.refreshMicrophone(input: true, permission: .denied)
        XCTAssertFalse(controls.canTalk)
        controls.refreshMicrophone(input: true, permission: .granted)
        XCTAssertTrue(controls.canTalk)
        controls.refreshMicrophone(input: false, permission: .granted)
        XCTAssertFalse(controls.canTalk)
        XCTAssertEqual(controls.features, camera.controls)
        controls.refreshMicrophone(input: true, permission: .granted)
        await controls.load(baseURL: base, cameraID: "no-talk",
                            advertised: CameraCapabilities(talk: false, light: true, siren: true))
        XCTAssertFalse(controls.canTalk)
        XCTAssertEqual(controls.features?.light, true)
        XCTAssertEqual(controls.features?.siren, true)
    }

    func testAudioDefaultsAndMuteScope() {
        var audio = CameraAudio()
        audio.hasOutput = true
        let other = Camera(id: "other", name: "Other", location: "", online: true,
                           recording: true, audioEnabled: true, controls: nil)
        let silent = Camera(id: "silent", name: "Silent", location: "", online: true,
                            recording: true, audioEnabled: false, controls: nil)
        audio.open(camera)
        XCTAssertTrue(audio.enabled)
        audio.open(other, startWithSound: false)
        XCTAssertFalse(audio.enabled)
        audio.muted = false
        audio.open(other, startWithSound: false)
        XCTAssertTrue(audio.enabled)
        audio.open(camera, startWithSound: false)
        XCTAssertFalse(audio.enabled)
        audio.open(camera, startWithSound: true)
        XCTAssertFalse(audio.enabled)
        audio.open(other, startWithSound: true)
        XCTAssertTrue(audio.enabled)
        var reopened = CameraAudio()
        reopened.hasOutput = true
        reopened.open(other, startWithSound: false)
        XCTAssertFalse(reopened.enabled)
        audio.muted = true
        audio.open(other) // Retry, seek, or resume the same view.
        XCTAssertFalse(audio.enabled)
        audio.open(camera)
        XCTAssertTrue(audio.enabled)
        audio.available = false // The fallback has no audio.
        XCTAssertFalse(audio.enabled)
        audio.open(camera)
        XCTAssertTrue(audio.enabled)
        audio.open(silent)
        XCTAssertFalse(audio.enabled)
        audio.open(camera)
        XCTAssertTrue(audio.enabled)
    }

    @MainActor
    func testAdvertisedControlsOverrideLegacyLookup() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [FixtureProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let controls = CameraControls()
        let base = URL(string: "http://recorder.invalid:8090")!
        let disabled = CameraCapabilities(talk: false, light: false, siren: false)
        await controls.load(baseURL: base, cameraID: "cam-1", advertised: disabled, session: session)
        XCTAssertEqual(controls.features, disabled)
        // The fixture only serves /controls on cam-1 and cam-2.
        await controls.load(baseURL: base, cameraID: "cam-3", advertised: camera.controls, session: session)
        XCTAssertEqual(controls.features, camera.controls)
        await controls.load(baseURL: base, cameraID: "cam-2", session: session)
        XCTAssertEqual(controls.features, camera.controls)
    }

    @MainActor
    func testIndependentWarningsStayBoundToTheLiveCamera() async throws {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [FixtureProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        let controls = CameraControls()
        let base = URL(string: "http://recorder.invalid:8090")!
        await controls.load(baseURL: base, cameraID: "cam-1", session: session)
        let first = try XCTUnwrap(controls.api)
        // No suspension between taps, so the start request is still pending.
        controls.setWarning(.light, active: true, on: first)
        controls.setWarning(.siren, active: true, on: first)
        controls.refreshMicrophone(input: true, permission: .granted)
        controls.refreshMicrophone(input: false, permission: .granted)
        XCTAssertTrue(controls.hasActiveControl)
        XCTAssertTrue(controls.isActive(.light))
        XCTAssertTrue(controls.isActive(.siren))
        controls.setTalk(active: false, on: first) { _ in XCTFail("No microphone was opened") }
        XCTAssertTrue(controls.isActive(.light))
        XCTAssertTrue(controls.isActive(.siren))
        controls.setWarning(.siren, active: false, on: first)
        controls.setWarning(.siren, active: true, on: first)
        XCTAssertTrue(controls.isStopping(.siren))
        XCTAssertTrue(controls.isActive(.light))
        XCTAssertFalse(controls.isStopping(.light))
        controls.setWarning(.light, active: false, on: first)
        XCTAssertTrue(controls.isStopping(.light))
        XCTAssertTrue(controls.isStopping(.siren))
        await controls.load(baseURL: base, cameraID: "cam-2", session: session)
        let second = try XCTUnwrap(controls.api)
        controls.setWarning(.siren, active: true, on: first)
        controls.setWarning(.siren, active: false, on: second)
        XCTAssertFalse(controls.hasActiveControl)
        XCTAssertNil(controls.message)
        controls.setWarning(.siren, active: true, on: second)
        controls.setWarning(.siren, active: false, on: first)
        XCTAssertTrue(controls.isActive(.siren))
        XCTAssertFalse(controls.isStopping(.siren))
        controls.setWarning(.light, active: true, on: second)
        controls.reset()
        XCTAssertFalse(controls.hasActiveControl)
        XCTAssertFalse(controls.isActive(.light))
        XCTAssertFalse(controls.isActive(.siren))
        XCTAssertNil(controls.api)
    }
    #endif

    func testOrigins() throws {
        for (input, expected) in [
            (" recorder ", "http://recorder:8090"),
            ("192.0.2.1:9000/", "http://192.0.2.1:9000"),
            ("[2001:db8::1]", "http://[2001:db8::1]:8090"),
            ("http://recorder.local/", "http://recorder.local"),
            ("https://recorder.invalid:8443", "https://recorder.invalid:8443")
        ] {
            XCTAssertEqual(try SauronAPI.parseAddress(input).absoluteString, expected)
        }
        for input in ["", "no spaces", "file:///tmp", "http://", "user@host", "host:0",
                      "host:65536", "host:", "host/path", "host?query", "host#fragment"] {
            XCTAssertThrowsError(try SauronAPI.parseAddress(input), input)
        }
    }

    func testSavedWallAndUnassignedCameras() async throws {
        let cameras = try await api.cameras()
        XCTAssertEqual(cameras.map(\.id), ["cam-1", "cam-2"])
        XCTAssertEqual(cameras.first, camera)
        XCTAssertEqual(cameras.last?.online, false)
        XCTAssertEqual(cameras.last?.audioEnabled, false)
        XCTAssertNil(cameras.last?.controls)
    }

    func testStreamRoutes() {
        XCTAssertEqual(api.liveURL(for: camera).absoluteString,
                       "http://recorder.invalid:8090/api/stream/hls/stream.m3u8?src=cam-1&mp4=1")
        XCTAssertEqual(api.liveFallbackURL(for: camera).query, "src=cam-1_sub&video=h264")
        XCTAssertEqual(api.snapshot(for: camera, width: 384).query, "src=cam-1&w=384")
        XCTAssertEqual(api.playback(for: camera, at: day.addingTimeInterval(100.75)).query,
                       "camera=cam-1&date=2026-02-03&sec=100&tier=main")
    }

    func testTimelineKeepsGapsAndFiltersMotionByCamera() async throws {
        let spans = try await api.timeline(for: camera, day: day.addingTimeInterval(3600))
        XCTAssertEqual(spans, [
            RecordingSpan(start: day, end: day.addingTimeInterval(60), isMotion: false),
            RecordingSpan(start: day.addingTimeInterval(25), end: day.addingTimeInterval(26), isMotion: true),
            RecordingSpan(start: day.addingTimeInterval(65), end: day.addingTimeInterval(90), isMotion: false)
        ])
    }

    func testPlaybackMetadataAndGaps() async throws {
        func url(_ sec: Int) -> URL {
            api.playback(for: camera, at: day.addingTimeInterval(TimeInterval(sec)))
        }
        let metadata = try await api.playbackInfo(for: url(100))
        XCTAssertEqual(metadata.offset, 10)
        XCTAssertEqual(metadata.duration, 210)
        let failures: [(Int, URLError.Code)] = [
            (80, .fileDoesNotExist), (300, .fileDoesNotExist), (301, .fileDoesNotExist), (302, .badServerResponse)
        ]
        for (sec, code) in failures {
            do {
                _ = try await api.playbackInfo(for: url(sec))
                XCTFail("Unexpected recording for \(sec)")
            } catch let error as URLError {
                XCTAssertEqual(error.code, code)
            }
        }
    }
}

private final class FixtureProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}

    override func startLoading() {
        let url = request.url!
        var status = 200, headers: [String: String] = [:]
        var body = ""
        switch (request.httpMethod ?? "", url.path) {
        case ("GET", "/api/v1/cameras/cam-1/controls"), ("GET", "/api/v1/cameras/cam-2/controls"):
            body = #"{"talk":true,"light":true,"siren":true}"#
        case ("POST", "/api/v1/cameras/cam-1/deterrence") where request.value(forHTTPHeaderField: "Content-Type") == "application/json":
            body = #"{"kind":"light","active":false}"#
        case ("GET", "/api/v1/bootstrap"):
            body = """
            {"cameras":[
              {"id":"cam-2","name":"Other","location":"","status":"offline","recordingActive":false,"audioEnabled":false},
              {"id":"cam-1","name":"View","location":"Zone","status":"online","recordingActive":true,"audioEnabled":true,
               "controls":{"talk":true,"light":true,"siren":true}}
            ],"layoutPrefs":{"layoutCameraSets":{"16":["missing","cam-1","cam-1"],"4":["cam-2"]}}}
            """
        case ("GET", "/api/v1/timeline") where url.query == "date=2026-02-03&cameras=cam-1":
            body = """
            {"segments":{"cam-1":[{"startSec":65,"endSec":90},{"startSec":0,"endSec":30},{"startSec":28,"endSec":60}]},
             "events":[{"cameraId":"cam-1","startSec":25,"durationSec":0},{"cameraId":"cam-2","startSec":50,"durationSec":1}]}
            """
        case ("HEAD", "/api/v1/recordings/play"):
            let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems
            let sec = items?.first(where: { $0.name == "sec" })?.value
            if sec == "301" { status = 404 }
            if sec != "302" {
                headers = ["X-Sauron-Segment-Start-Sec": "90", "X-Sauron-Segment-End-Sec": "300",
                           "X-Sauron-Play-Start-Sec": "90", "X-Sauron-Seek-Offset-Sec": "10"]
            }
        default:
            status = 400
        }
        let response = HTTPURLResponse(url: url, statusCode: status, httpVersion: nil, headerFields: headers)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        if !body.isEmpty { client?.urlProtocol(self, didLoad: Data(body.utf8)) }
        client?.urlProtocolDidFinishLoading(self)
    }
}
