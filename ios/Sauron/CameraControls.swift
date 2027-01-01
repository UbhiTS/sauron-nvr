import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

struct CameraCapabilities: Decodable, Sendable, Hashable {
    let talk, light, siren: Bool

    func supports(_ kind: CameraWarning) -> Bool { kind == .light ? light : siren }
}

enum CameraWarning: String, Codable, CaseIterable, Hashable, Sendable {
    case light, siren
}

// Never redirect an action or a microphone connection to another host.
private final class NoControlRedirects: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

final class CameraControlAPI: Sendable {
    private let url: URL
    private let session: URLSession
    private static let shared: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.urlCache = nil
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.timeoutIntervalForResource = 40
        return URLSession(configuration: config, delegate: NoControlRedirects(), delegateQueue: nil)
    }()

    init(baseURL: URL, cameraID: String, session: URLSession? = nil) throws {
        guard !cameraID.isEmpty, cameraID != ".", cameraID != "..",
              cameraID.rangeOfCharacter(from: CharacterSet(charactersIn: "/\\%?#")) == nil,
              let scheme = baseURL.scheme?.lowercased(), ["http", "https"].contains(scheme) else {
            throw URLError(.badURL)
        }
        url = baseURL.appendingPathComponent("api/v1/cameras").appendingPathComponent(cameraID)
        self.session = session ?? Self.shared
    }

    private func request(_ path: String, body: Data? = nil, timeout: TimeInterval = 5) async throws -> Data {
        var request = URLRequest(url: url.appendingPathComponent(path), timeoutInterval: timeout)
        if let body {
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = body
        }
        let (data, response) = try await session.data(for: request)
        guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
        return data
    }

    func capabilities() async throws -> CameraCapabilities {
        try JSONDecoder().decode(CameraCapabilities.self, from: await request("controls"))
    }

    func deterrence(_ kind: CameraWarning, active: Bool) async throws {
        struct Command: Codable, Equatable {
            let kind: CameraWarning
            let active: Bool
        }
        let command = Command(kind: kind, active: active)
        // Leave time for all three server-side attempts to confirm an Off.
        let data = try await request("deterrence", body: JSONEncoder().encode(command), timeout: active ? 5 : 8)
        guard try JSONDecoder().decode(Command.self, from: data) == command else {
            throw URLError(.badServerResponse)
        }
    }

    func talkURL() throws -> URL {
        var parts = URLComponents(url: url.appendingPathComponent("talk"), resolvingAgainstBaseURL: false)
        parts?.scheme = url.scheme?.lowercased() == "https" ? "wss" : "ws"
        guard let result = parts?.url else { throw URLError(.badURL) }
        return result
    }

    #if canImport(SwiftUI)
    func talkSocket() throws -> URLSessionWebSocketTask {
        let socket = session.webSocketTask(with: try talkURL())
        socket.maximumMessageSize = 4096
        return socket
    }
    #endif
}

#if canImport(SwiftUI)
import SwiftUI
import AVFoundation

@MainActor
struct CameraControlBar: View {
    @ObservedObject var controls: CameraControls
    let name: String
    let visible: Bool
    let listening: Bool?
    let toggleSpeaker: () -> Void
    let sound: (Bool) -> Void
    private var status: String {
        var labels = [String]()
        if controls.voice == .connecting { labels.append("Connecting microphone…") }
        if controls.voice == .speaking { labels.append("Mic live") }
        labels += CameraWarning.allCases.compactMap { controls.status(for: $0) }
        return labels.joined(separator: " · ")
    }

    var body: some View {
        VStack(spacing: 4) {
            HStack(spacing: 10) {
                if let listening {
                    Button(action: toggleSpeaker) {
                        icon(listening ? "speaker.wave.2.fill" : "speaker.slash.fill",
                             active: listening ? .blue : nil)
                    }
                    .accessibilityLabel(listening ? "Mute camera audio" : "Listen to camera")
                    .disabled(controls.voice != .idle)
                }
                if let client = controls.api, let features = controls.features {
                    if controls.canTalk { microphone(client) }
                    if features.light { warningButton(.light, on: client) }
                    if features.siren { warningButton(.siren, on: client) }
                }
            }
            .buttonStyle(.plain)
            if !status.isEmpty {
                Text(status).font(.caption.bold()).foregroundStyle(.white)
                    .padding(.horizontal, 10).padding(.vertical, 4)
                    .background(.black.opacity(0.8), in: Capsule())
                    .allowsHitTesting(false)
            }
            if let message = controls.message {
                Text(message).font(.caption).foregroundStyle(Brand.amber)
                    .padding(6).background(.black.opacity(0.85), in: RoundedRectangle(cornerRadius: 8))
                    .allowsHitTesting(false)
            }
        }
        .opacity(visible ? 1 : 0)
        .allowsHitTesting(visible)
        .accessibilityHidden(!visible)
    }

    private func icon(_ symbol: String, active: Color? = nil) -> some View {
        Image(systemName: symbol)
            .font(.system(size: 20, weight: .medium))
            .foregroundStyle(.white)
            .frame(width: 44, height: 44)
            .background(active ?? .black.opacity(0.78), in: Circle())
            .overlay(Circle().stroke(.white.opacity(0.36), lineWidth: 1))
            .contentShape(Circle())
    }

    private func microphone(_ client: CameraControlAPI) -> some View {
        let active = controls.voice != .idle
        let label = active ? "Stop microphone" : "Talk"
        return Button {
            controls.setTalk(active: !active, on: client, sound: sound)
        } label: {
            icon(active ? "stop.fill" : "mic.fill", active: active ? .blue : nil)
        }
        .accessibilityLabel(Text("\(label) on \(name)"))
        .accessibilityHint(active ? "Stops transmitting." : "Starts the microphone for up to 30 seconds.")
        .id(active ? "stop-talk" : "talk")
    }

    private func warningButton(_ kind: CameraWarning, on client: CameraControlAPI) -> some View {
        let active = controls.isActive(kind)
        let title = active ? (controls.isStopping(kind) ? "Stopping…" : "Stop \(kind.rawValue)") : kind.rawValue.capitalized
        let symbol = kind == .light ? "lightbulb.fill" : "light.beacon.max.fill"
        let color: Color = kind == .light ? .orange : .red
        return Button {
            controls.setWarning(kind, active: !active, on: client)
        } label: {
            icon(active ? "stop.fill" : symbol, active: active ? color : nil)
        }
        .disabled(controls.isStopping(kind))
        .accessibilityLabel(Text("\(title) on \(name)"))
        .accessibilityHint(active ? "Stops the warning." : "Starts immediately for up to 10 seconds.")
        .id(active ? "stop-\(kind.rawValue)" : kind.rawValue)
    }
}

@MainActor
final class CameraControls: ObservableObject {
    enum Voice { case idle, connecting, speaking }
    private struct Warning {
        let activation: Task<Bool, Never>
        let expiry: Task<Void, Never>
        let limit: ContinuousClock.Instant
        var confirmed = false
        var stopping = false
    }
    @Published private(set) var features: CameraCapabilities?
    @Published private var warnings = [CameraWarning: Warning]()
    @Published private var microphoneAvailable = false
    @Published private(set) var voice: Voice = .idle
    @Published private(set) var message: String?
    private(set) var api: CameraControlAPI?
    private var socket: URLSessionWebSocketTask?
    private var connection: Task<Void, Never>?
    private var sender: Task<Void, Never>?
    private var deadline: Task<Void, Never>?
    private var engine: AVAudioEngine?
    private var restoreSound: (() -> Void)?

    var hasActiveControl: Bool { voice != .idle || !warnings.isEmpty }
    var canTalk: Bool { microphoneAvailable && features?.talk == true }
    func isActive(_ kind: CameraWarning) -> Bool { warnings[kind] != nil }
    func isStopping(_ kind: CameraWarning) -> Bool { warnings[kind]?.stopping == true }

    func status(for kind: CameraWarning) -> String? {
        guard let warning = warnings[kind] else { return nil }
        if warning.stopping { return "Stopping \(kind.rawValue)…" }
        return warning.confirmed ? "\(kind.rawValue.capitalized) on" : "Starting \(kind.rawValue)…"
    }

    func load(baseURL: URL, cameraID: String, advertised: CameraCapabilities? = nil,
              session: URLSession? = nil) async {
        guard !Task.isCancelled else { return }
        reset()
        guard let client = try? CameraControlAPI(baseURL: baseURL, cameraID: cameraID, session: session) else { return }
        api = client
        if let advertised {
            features = advertised
            return
        }
        // Older recorders only expose capabilities on the per-camera route.
        for attempt in 0...2 {
            guard !Task.isCancelled, client === api else { return }
            do {
                let result = try await client.capabilities()
                guard !Task.isCancelled, client === api else { return }
                features = result
                return
            } catch let error as URLError where attempt < 2 &&
                [.networkConnectionLost, .timedOut, .cannotConnectToHost].contains(error.code) {
                do { try await Task.sleep(for: .milliseconds(500 * (attempt + 1))) } catch { return }
            } catch { return }
        }
    }

    func reset() {
        endTalk(restore: false)
        for kind in CameraWarning.allCases where isActive(kind) {
            stopWarning(kind)
            clearWarning(kind)
        }
        api = nil
        features = nil
        message = nil
    }

    func setWarning(_ kind: CameraWarning, active: Bool, on api: CameraControlAPI) {
        guard self.api === api, features?.supports(kind) == true, !isStopping(kind) else { return }
        // A tap on Stop must never restart an output that expired during the tap.
        guard active else { stopWarning(kind); return }
        guard !isActive(kind) else { return }
        message = nil
        let limit = ContinuousClock.now.advanced(by: .seconds(10))
        let start = Task { [weak self] in
            guard self?.api === api, self?.warnings[kind]?.limit == limit,
                  self?.isStopping(kind) == false else { return false }
            do {
                try await api.deterrence(kind, active: true)
                return true
            } catch { return false }
        }
        let expiry = Task<Void, Never> { [weak self] in
            let ok = await start.value
            guard !Task.isCancelled, self?.warnings[kind]?.limit == limit else { return }
            if ok {
                self?.warnings[kind]?.confirmed = true
                // The recorder owns the 10-second cutoff even if the phone goes offline.
                do { try await Task.sleep(until: limit, clock: .continuous) } catch { return }
                guard !Task.isCancelled, self?.isStopping(kind) == false else { return }
            } else if self?.isStopping(kind) == false {
                self?.message = "Couldn’t confirm \(kind.rawValue) activation."
            }
            self?.clearWarning(kind)
        }
        warnings[kind] = Warning(activation: start, expiry: expiry, limit: limit)
    }

    private func stopWarning(_ kind: CameraWarning) {
        guard let api, let warning = warnings[kind], !warning.stopping else { return }
        warnings[kind]?.stopping = true
        // Keep the ordered stop alive across dismissal. Never stop another
        // viewer's warning if our own activation was rejected as busy.
        Task { [weak self] in
            let started = await warning.activation.value
            if started && ContinuousClock.now < warning.limit {
                do { try await api.deterrence(kind, active: false) }
                catch {
                    guard self?.api === api, self?.warnings[kind]?.limit == warning.limit else { return }
                    self?.message = "Couldn’t confirm \(kind.rawValue) stopped."
                    if ContinuousClock.now < warning.limit {
                        self?.warnings[kind]?.stopping = false
                        return
                    }
                }
            }
            guard self?.api === api, self?.warnings[kind]?.limit == warning.limit else { return }
            self?.clearWarning(kind)
        }
    }

    private func clearWarning(_ kind: CameraWarning) {
        warnings.removeValue(forKey: kind)?.expiry.cancel()
    }

    // Checking the device doesn't change the playback category or request access.
    func refreshMicrophone(input: Bool = AVAudioSession.sharedInstance().isInputAvailable,
                           permission: AVAudioApplication.recordPermission = AVAudioApplication.shared.recordPermission) {
        let available = input && (permission == .granted || permission == .undetermined)
        guard microphoneAvailable != available else { return }
        microphoneAvailable = available
        if !available { endTalk() }
    }

    func setTalk(active: Bool, on api: CameraControlAPI, sound: @escaping (Bool) -> Void) {
        guard self.api === api, features?.talk == true else { return }
        guard active else { endTalk(); return }
        guard voice == .idle else { return }
        let permission = AVAudioApplication.shared.recordPermission
        refreshMicrophone(permission: permission)
        guard canTalk else { return }
        message = nil
        if permission == .undetermined {
            // A permission prompt can background the live view. Require a fresh tap afterward.
            AVAudioApplication.requestRecordPermission { [weak self] _ in
                Task { @MainActor in self?.refreshMicrophone() }
            }
            return
        }
        guard let channel = try? api.talkSocket() else { return }
        sound(false)
        restoreSound = { sound(true) }
        socket = channel
        voice = .connecting
        deadline = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(6)) } catch { return }
            self?.failTalk(channel)
        }
        connection = Task { [weak self] in
            do {
                guard !Task.isCancelled, self?.socket === channel else { return }
                let limit = ContinuousClock.now.advanced(by: .seconds(30))
                channel.resume()
                let reply = try await channel.receive()
                guard !Task.isCancelled, self?.socket === channel else { return }
                struct Reply: Decodable { let ready: Bool?; let error: String? }
                guard case let .string(json) = reply,
                      let response = try? JSONDecoder().decode(Reply.self, from: Data(json.utf8)),
                      response.ready == true, response.error == nil else {
                    self?.failTalk(channel)
                    return
                }
                try self?.beginCapture(channel, until: limit)
                // A second server message or a close ends the session.
                _ = try await channel.receive()
            } catch {}
            self?.failTalk(channel)
        }
    }

    private func beginCapture(_ channel: URLSessionWebSocketTask, until limit: ContinuousClock.Instant) throws {
        let audio = AVAudioSession.sharedInstance()
        try audio.setCategory(.playAndRecord, mode: .voiceChat)
        try audio.setActive(true)
        guard audio.isInputAvailable, !audio.currentRoute.inputs.isEmpty else { throw URLError(.resourceUnavailable) }
        let engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard let encoder = PCMFrameEncoder(input: format) else { throw URLError(.cannotDecodeContentData) }
        let (stream, output) = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(8))
        input.installTap(onBus: 0, bufferSize: AVAudioFrameCount(format.sampleRate / 50),
                         format: format, block: encoder.tap(output))
        self.engine = engine
        try engine.start()
        voice = .speaking
        deadline?.cancel()
        deadline = Task { [weak self] in
            do { try await Task.sleep(until: limit, clock: .continuous) } catch { return }
            guard self?.socket === channel else { return }
            self?.endTalk()
        }
        sender = Task { [weak self] in
            do {
                for await frame in stream {
                    guard !Task.isCancelled, self?.socket === channel else { return }
                    try await channel.send(.data(frame))
                }
            } catch {}
            self?.failTalk(channel)
        }
    }

    private func failTalk(_ channel: URLSessionWebSocketTask) {
        guard socket === channel else { return }
        endTalk()
        message = "Talk unavailable. Tap to try again."
    }

    func endTalk(restore: Bool = true) {
        guard let channel = socket else { return }
        socket = nil
        deadline?.cancel()
        sender?.cancel()
        connection?.cancel()
        channel.cancel(with: .normalClosure, reason: nil)
        engine?.inputNode.removeTap(onBus: 0)
        engine?.stop()
        engine = nil
        deadline = nil
        sender = nil
        connection = nil
        if let restoreSound {
            let audio = AVAudioSession.sharedInstance()
            try? audio.setActive(false, options: .notifyOthersOnDeactivation)
            try? audio.setCategory(.playback, mode: .moviePlayback)
            if restore { restoreSound() }
            self.restoreSound = nil
        }
        voice = .idle
    }
}

// Used serially by the input tap only. Preserve resampling state and partial
// frames across tap callbacks, whose size varies by hardware and audio route.
private final class PCMFrameEncoder {
    private let converter: AVAudioConverter
    private let buffer: AVAudioPCMBuffer
    private var pending = Data()

    init?(input: AVAudioFormat) {
        guard input.sampleRate > 0, input.channelCount > 0,
              let format = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000,
                                         channels: 1, interleaved: true),
              let converter = AVAudioConverter(from: input, to: format),
              let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 4096) else { return nil }
        self.converter = converter
        self.buffer = buffer
    }

    func tap(_ stream: AsyncStream<Data>.Continuation) -> AVAudioNodeTapBlock {
        { buffer, _ in self.append(buffer, to: stream) }
    }

    private func append(_ input: AVAudioPCMBuffer, to stream: AsyncStream<Data>.Continuation) {
        var supplied = false
        buffer.frameLength = 0
        let status = converter.convert(to: buffer, error: nil) { _, state in
            if supplied { state.pointee = .noDataNow; return nil }
            supplied = true
            state.pointee = .haveData
            return input
        }
        guard status != .error, let bytes = buffer.audioBufferList.pointee.mBuffers.mData else {
            stream.finish()
            return
        }
        // Native Int16 is little-endian on iPhone. Each 20 ms packet holds 320 samples.
        pending.append(bytes.assumingMemoryBound(to: UInt8.self), count: Int(buffer.frameLength) * 2)
        while pending.count >= 640 {
            stream.yield(Data(pending.prefix(640)))
            pending.removeFirst(640)
        }
    }
}
#endif
