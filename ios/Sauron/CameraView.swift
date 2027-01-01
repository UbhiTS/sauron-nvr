import SwiftUI
import AVFoundation
import Combine
import UIKit

@MainActor
struct CameraView: View {
    let api: SauronAPI
    let cameras: [Camera]
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @StateObject private var playback = CameraPlayback()
    @StateObject private var actions = CameraControls()
    @State private var cameraID: String
    @State private var showTimeline = false
    @State private var spans: [RecordingSpan] = []
    @State private var timelineError = false
    @State private var refresh = 0
    @State private var iconsVisible = true
    @State private var revealID = 0

    init(api: SauronAPI, cameras: [Camera], initialID: String) {
        self.api = api
        self.cameras = cameras
        _cameraID = State(initialValue: initialID)
    }

    private var camera: Camera? { cameras.first { $0.id == cameraID } ?? cameras.first }
    private var day: Date { Calendar.current.startOfDay(for: playback.position ?? .now) }
    private var liveCameraID: String? {
        scenePhase == .active && !playback.interrupted && playback.position == nil && playback.state == .ready ? camera?.id : nil
    }

    private struct RevealKey: Equatable {
        let camera: String?
        let features: CameraCapabilities?
        let pinned: Bool
        let message: String?
        let touch: Int
    }

    private var pinned: Bool { voiceOver || actions.hasActiveControl }

    var body: some View {
        GeometryReader { size in
            let landscape = size.size.width > size.size.height
            VStack(spacing: 0) {
                header(landscape: landscape)
                if let camera {
                    stage(camera)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(.black)
                        .clipped()
                    if !landscape || showTimeline {
                        controls(camera, compact: landscape)
                    }
                } else {
                    ContentUnavailableView("No cameras", systemImage: "video.slash")
                }
            }
        }
        .background(Brand.background.ignoresSafeArea())
        .preferredColorScheme(.dark)
        .tint(Brand.amber)
        .onAppear { resume() }
        .onDisappear { stop() }
        .onChange(of: scenePhase) {
            if scenePhase == .active { resume() } else { stop() }
        }
        .task(id: liveCameraID) {
            guard !Task.isCancelled else { return }
            if let camera, liveCameraID == camera.id {
                await actions.load(baseURL: api.baseURL, cameraID: camera.id, advertised: camera.controls)
            } else {
                actions.reset()
            }
        }
        .task(id: RevealKey(camera: liveCameraID, features: actions.features, pinned: pinned,
                            message: actions.message, touch: revealID)) {
            guard !Task.isCancelled else { return }
            iconsVisible = true
            guard liveCameraID != nil, !pinned else { return }
            do { try await Task.sleep(for: reduceMotion ? .seconds(3) : .milliseconds(1500)) } catch { return }
            guard !Task.isCancelled, !pinned else { return }
            // Disable hit testing as the fade starts so a tap only reveals the controls.
            withAnimation(reduceMotion ? nil : .linear(duration: 1.5)) { iconsVisible = false }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.routeChangeNotification)
            .receive(on: RunLoop.main)) { _ in refreshAudioRoute() }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.interruptionNotification)
            .receive(on: RunLoop.main)) { note in
            guard scenePhase == .active,
                  let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
                  let type = AVAudioSession.InterruptionType(rawValue: raw) else { return }
            switch type {
            case .began:
                guard actions.hasActiveControl || playback.audioActive else { return }
                actions.reset()
                playback.interrupt()
            case .ended:
                refreshAudioRoute()
                let flags = note.userInfo?[AVAudioSessionInterruptionOptionKey] as? UInt ?? 0
                let resumeAudio = AVAudioSession.InterruptionOptions(rawValue: flags).contains(.shouldResume)
                playback.endInterruption(listen: resumeAudio)
            @unknown default: break
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: .NSCalendarDayChanged)) { _ in
            if playback.position == nil { refresh += 1 }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVPlayerItem.didPlayToEndTimeNotification)
            .receive(on: RunLoop.main)) { note in
            guard let camera, let item = note.object as? AVPlayerItem,
                  item === playback.player.currentItem, playback.playing, playback.state == .ready,
                  let end = playback.segment?.end else { return }
            // The API rounds segment boundaries down to full seconds.
            let next = end.addingTimeInterval(1)
            playback.open(api, camera, at: next >= .now ? nil : next, play: true)
        }
        .task(id: TrackKey(cameraID: cameraID, day: day, active: scenePhase == .active, refresh: refresh)) {
            guard let camera, scenePhase == .active else { return }
            let requestedDay = day
            spans = []
            timelineError = false
            while !Task.isCancelled {
                do {
                    let result = try await api.timeline(for: camera, day: requestedDay)
                    try Task.checkCancellation()
                    spans = result
                    timelineError = false
                } catch {
                    guard !Task.isCancelled else { return }
                    timelineError = true
                }
                guard Calendar.current.isDateInToday(requestedDay) else { return }
                do { try await Task.sleep(for: .seconds(60)) } catch { return }
            }
        }
    }

    private struct TrackKey: Equatable {
        let cameraID: String
        let day: Date
        let active: Bool
        let refresh: Int
    }

    private func refreshAudioRoute() {
        guard scenePhase == .active else { return }
        playback.refreshOutput(talking: actions.voice != .idle)
        actions.refreshMicrophone()
    }

    private func resume() {
        guard let camera, scenePhase == .active else { return }
        refreshAudioRoute()
        playback.open(api, camera, at: playback.position, play: playback.playing)
    }

    private func stop() {
        actions.reset()
        playback.stop()
    }

    private func cycle(_ step: Int) {
        guard let camera, let index = cameras.firstIndex(where: { $0.id == camera.id }) else { return }
        actions.reset()
        let next = cameras[(index + step + cameras.count) % cameras.count]
        cameraID = next.id
        playback.open(api, next, at: playback.position, play: playback.playing)
    }

    private func seek(_ date: Date) {
        guard let camera else { return }
        let target = date >= .now ? nil : date
        if target == nil && playback.position == nil && playback.state == .ready { return }
        actions.reset()
        playback.open(api, camera, at: target, play: target == nil || playback.playing)
    }

    private func header(landscape: Bool) -> some View {
        HStack(spacing: 8) {
            icon("chevron.down", "Close camera") { stop(); dismiss() }
            VStack(alignment: .leading, spacing: 2) {
                Text(camera?.name ?? "Sauron").font(.headline)
                if let location = camera?.location, !location.isEmpty && !landscape {
                    Text(location).font(.caption).foregroundStyle(.secondary)
                }
            }
            .lineLimit(1)
            Spacer(minLength: 0)
            if landscape {
                icon("calendar.badge.clock", showTimeline ? "Hide timeline" : "Show timeline") {
                    showTimeline.toggle()
                }
                .foregroundStyle(showTimeline ? Brand.amber : .white)
            }
            if playback.position != nil && playback.audio.canListen {
                icon(playback.audioActive ? "speaker.wave.2.fill" : "speaker.slash.fill",
                     playback.audioActive ? "Mute" : "Unmute", action: toggleSpeaker)
                    .disabled(playback.interrupted || playback.state != .ready)
            } else if playback.position == nil && playback.state == .ready {
                HStack(spacing: 6) {
                    Circle().fill(Brand.online).frame(width: 7, height: 7)
                    Text(playback.usingFallback ? "LIVE · SD" : "LIVE")
                }
                .font(.caption.monospacedDigit().weight(.semibold))
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, landscape ? 0 : 6)
    }

    private func toggleSpeaker() {
        guard actions.voice == .idle else { return }
        playback.toggleSpeaker()
        revealID &+= 1
    }

    private func stage(_ camera: Camera) -> some View {
        let visible = iconsVisible || pinned || liveCameraID == nil
        return ZStack {
            ZoomableVideo(playback: playback) { revealID &+= 1 }
                .id(camera.id)
            if playback.state != .ready {
                Color.black
                VStack(spacing: 8) {
                    Image("TitaniumEye").resizable().scaledToFit()
                        .frame(maxWidth: 92, maxHeight: 92)
                        .accessibilityHidden(true)
                    switch playback.state {
                    case .loading:
                        ProgressView().tint(Brand.amber)
                    case .gap:
                        Text("No recording at this time").font(.subheadline.weight(.medium))
                        if let date = playback.position,
                           let next = spans.first(where: { !$0.isMotion && $0.start > date }) {
                            Button("Next recording") {
                                seek(next.start.addingTimeInterval(min(1, next.end.timeIntervalSince(next.start) / 2)))
                            }
                            .buttonStyle(.bordered)
                        }
                    case .issue(let message):
                        Text(message).font(.subheadline.weight(.medium))
                        Button("Retry") {
                            playback.open(api, camera, at: playback.position, play: true, force: true)
                        }
                        .buttonStyle(.bordered)
                    case .ready: EmptyView()
                    }
                }
                .multilineTextAlignment(.center)
                .padding(.horizontal, 54)
            }
            if cameras.count > 1 {
                HStack {
                    icon("chevron.left", "Previous camera") { cycle(-1) }
                        .background(.black.opacity(0.46), in: Circle())
                    Spacer()
                    icon("chevron.right", "Next camera") { cycle(1) }
                        .background(.black.opacity(0.46), in: Circle())
                }
                .padding(.horizontal, 6)
                .opacity(visible ? 1 : 0)
                .allowsHitTesting(visible)
                .accessibilityHidden(!visible)
            }
        }
        .overlay(alignment: .top) {
            if liveCameraID == camera.id {
                // An output may connect during Talk. Recheck the mute preference on return.
                let resumeSound = playback.audioActive || !playback.audio.hasOutput
                CameraControlBar(controls: actions, name: camera.name, visible: visible,
                                 listening: playback.audio.canListen ? playback.audioActive : nil,
                                 toggleSpeaker: toggleSpeaker) { [playback] restore in
                    playback.updateAudio(suspended: !restore || !resumeSound)
                }
                .id(camera.id)
                .padding(.top, 10)
            }
        }
        .overlay(alignment: .topLeading) {
            if let position = playback.position {
                HStack(spacing: 6) {
                    Image(systemName: "clock.fill").foregroundStyle(Brand.amber)
                    Text(position, format: .dateTime.hour().minute().second())
                }
                .font(.caption.monospacedDigit().weight(.semibold))
                .padding(.vertical, 6).padding(.horizontal, 10)
                .background(.black.opacity(0.6), in: Capsule())
                .allowsHitTesting(false)
                .padding(10)
            }
        }
    }

    private func controls(_ camera: Camera, compact: Bool) -> some View {
        VStack(spacing: compact ? 0 : 8) {
            HStack(spacing: 2) {
                DatePicker("Recording date", selection: Binding(
                    get: { playback.position ?? .now }, set: { seek($0) }
                ), in: ...Date.now, displayedComponents: .date)
                .datePickerStyle(.compact)
                .labelsHidden()
                Spacer(minLength: 0)
                icon("gobackward.15", "Back fifteen seconds") {
                    seek((playback.position ?? .now).addingTimeInterval(-15))
                }
                if let date = playback.position {
                    icon(playback.playing ? "pause.fill" : "play.fill",
                         playback.playing ? "Pause" : "Play") { playback.togglePlay() }
                        .disabled(playback.state != .ready)
                    icon("goforward.15", "Forward fifteen seconds") { seek(date.addingTimeInterval(15)) }
                }
                Spacer(minLength: 0)
                Button("Live") { playback.open(api, camera, at: nil, play: true) }
                    .font(.subheadline.bold())
                    .foregroundStyle(playback.position == nil ? Brand.online : Brand.amber)
                    .frame(minWidth: 46, minHeight: 44)
                    .disabled(playback.position == nil)
                    .accessibilityLabel("Return to live today")
            }
            TimelineView(.periodic(from: .now, by: playback.position == nil ? 1 : 60)) { tick in
                RecordingTimeline(day: day, cursor: playback.position ?? tick.date,
                                  live: playback.position == nil, spans: spans,
                                  seek: seek, tint: Brand.amber)
            }
            if timelineError {
                Button("Timeline unavailable · Retry") { refresh += 1 }.font(.caption)
            }
        }
        .padding(.horizontal, compact ? 14 : 12)
        .padding(.vertical, compact ? 0 : 10)
        .background(Brand.panel.ignoresSafeArea(edges: .bottom))
    }

    private func icon(_ name: String, _ label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: name).font(.system(size: 18, weight: .semibold))
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(Text(label))
    }
}

@MainActor
private struct ZoomableVideo: View {
    let playback: CameraPlayback
    let reveal: () -> Void
    @State private var zoom: CGFloat = 1
    @State private var offset = CGSize.zero
    @GestureState private var scale: CGFloat = 1
    @GestureState private var drag = CGSize.zero

    private func bounded(_ size: CGSize, zoom: CGFloat, by shift: CGSize) -> CGSize {
        let content = playback.layer?.videoRect.size ?? size
        let x = max(0, content.width * zoom - size.width) / 2
        let y = max(0, content.height * zoom - size.height) / 2
        return CGSize(width: min(x, max(-x, offset.width + shift.width)),
                      height: min(y, max(-y, offset.height + shift.height)))
    }

    var body: some View {
        GeometryReader { geometry in
            let factor = min(8, max(1, zoom * scale))
            CameraSurface(playback: playback)
                .scaleEffect(factor)
                .offset(bounded(geometry.size, zoom: factor, by: drag))
                .frame(width: geometry.size.width, height: geometry.size.height)
                .contentShape(Rectangle())
                .gesture(MagnifyGesture()
                    .updating($scale) { value, state, _ in state = value.magnification }
                    .onEnded { value in
                        zoom = min(8, max(1, zoom * value.magnification))
                        offset = bounded(geometry.size, zoom: zoom, by: .zero)
                    })
                .simultaneousGesture(DragGesture()
                    .updating($drag) { value, state, _ in state = value.translation }
                    .onEnded { offset = bounded(geometry.size, zoom: zoom, by: $0.translation) })
                .simultaneousGesture(TapGesture(count: 2).exclusively(before: TapGesture())
                    .onEnded { tap in
                        switch tap {
                        case .first: zoom = zoom == 1 ? 2 : 1; offset = .zero
                        case .second: reveal()
                        }
                    })
        }
    }
}

private final class CameraPlayerView: UIView {
    override class var layerClass: AnyClass { AVPlayerLayer.self }
    var videoLayer: AVPlayerLayer { layer as! AVPlayerLayer }
}

@MainActor
private struct CameraSurface: UIViewRepresentable {
    let playback: CameraPlayback

    func makeUIView(context: Context) -> CameraPlayerView {
        let view = CameraPlayerView()
        view.videoLayer.videoGravity = .resizeAspect
        view.videoLayer.player = playback.player
        playback.layer = view.videoLayer
        return view
    }

    func updateUIView(_ uiView: CameraPlayerView, context: Context) {}

    static func dismantleUIView(_ uiView: CameraPlayerView, coordinator: ()) {
        uiView.videoLayer.player = nil
    }
}

// One instance per full-screen visit. Audio interruptions and stream changes
// may silence playback temporarily without changing the user's speaker choice.
struct CameraAudio {
    static let startWithSoundKey = "startSingleCameraWithSound"
    private(set) var cameraID: String?
    var available = false
    var hasOutput = false
    var muted = false
    var canListen: Bool { available && hasOutput }
    var enabled: Bool { canListen && !muted }

    mutating func open(_ camera: Camera, startWithSound: Bool = true) {
        if cameraID != camera.id { muted = !startWithSound }
        cameraID = camera.id
        available = camera.audioEnabled
    }
}

@MainActor
private final class CameraPlayback: ObservableObject {
    enum State: Equatable { case loading, ready, gap, issue(String) }
    @Published private(set) var state: State = .loading
    @Published private(set) var position: Date?
    @Published private(set) var playing = true
    @Published private(set) var usingFallback = false
    private(set) var segment: DateInterval?
    let player = AVPlayer()
    weak var layer: AVPlayerLayer?
    @Published private(set) var audio = CameraAudio()
    private var work: Task<Void, Never>?
    @Published private(set) var audioActive = false
    @Published private(set) var interrupted = false

    func interrupt() {
        interrupted = true
        updateAudio()
        player.pause()
    }

    func endInterruption(listen: Bool) {
        guard interrupted else { return }
        interrupted = false
        if listen { updateAudio() }
        if playing { player.play() }
    }

    func open(_ api: SauronAPI, _ camera: Camera, at date: Date?, play: Bool, force: Bool = false) {
        work?.cancel()
        interrupted = false
        player.pause()
        player.currentItem?.cancelPendingSeeks()
        let target = date.map { Date(timeIntervalSince1970: floor($0.timeIntervalSince1970)) }
        let reuse = !force && audio.cameraID == camera.id && player.currentItem?.status == .readyToPlay
            && target.map { time in
                guard let segment else { return false }
                return time >= segment.start && time < segment.end
            } == true
        if !reuse { clearItem() }
        let startWithSound = UserDefaults.standard.object(forKey: CameraAudio.startWithSoundKey) as? Bool ?? true
        audio.open(camera, startWithSound: startWithSound)
        position = target
        playing = play
        usingFallback = false
        state = .loading
        if !camera.online && target == nil && !force {
            updateAudio(suspended: true)
            state = .issue("Camera offline")
            return
        }
        if !audio.enabled { updateAudio() }
        work = Task { [weak self] in
            guard let self, !Task.isCancelled else { return }
            do {
                if let target {
                    if !reuse {
                        let url = api.playback(for: camera, at: target)
                        let info = try await api.playbackInfo(for: url)
                        try Task.checkCancellation()
                        segment = DateInterval(start: target.addingTimeInterval(-info.offset),
                                               duration: info.duration)
                        install(url, live: false)
                    }
                    guard let segment else { throw URLError(.badServerResponse) }
                    try await start(offset: target.timeIntervalSince(segment.start))
                } else {
                    install(api.liveURL(for: camera), live: true)
                    do {
                        try await start(offset: nil)
                    } catch {
                        try Task.checkCancellation()
                        state = .loading
                        clearItem()
                        usingFallback = true
                        audio.available = false
                        updateAudio()
                        install(api.liveFallbackURL(for: camera), live: true)
                        try await start(offset: nil)
                    }
                }
            } catch {
                guard !Task.isCancelled else { return }
                clearItem()
                updateAudio(suspended: true)
                if (error as? URLError)?.code == .fileDoesNotExist {
                    state = .gap
                } else {
                    state = .issue(target == nil ? "Live stream unavailable" : "Playback unavailable")
                }
            }
        }
    }

    private func install(_ url: URL, live: Bool) {
        let item = AVPlayerItem(url: url)
        item.preferredForwardBufferDuration = live ? 2 : 6
        item.canUseNetworkResourcesForLiveStreamingWhilePaused = false
        player.replaceCurrentItem(with: item)
    }

    private func start(offset: TimeInterval?) async throws {
        guard let item = player.currentItem else { throw URLError(.badServerResponse) }
        let deadline = ContinuousClock.now.advanced(by: .seconds(15))
        while item.status != .readyToPlay {
            guard item.status != .failed, ContinuousClock.now < deadline else { throw URLError(.timedOut) }
            try await Task.sleep(for: .milliseconds(60))
        }
        try Task.checkCancellation()
        if let offset, offset > 0 || player.currentTime().seconds > 0.1 {
            // Cancel a hung range request, and never reveal the segment's first
            // frame under a later point on the recording timeline.
            let timeout = Task {
                try await Task.sleep(for: .seconds(12))
                item.cancelPendingSeeks()
            }
            let ok = await player.seek(to: CMTime(seconds: offset, preferredTimescale: 600),
                                       toleranceBefore: .zero, toleranceAfter: .zero)
            timeout.cancel()
            try Task.checkCancellation()
            guard ok else { throw URLError(.cannotDecodeContentData) }
        }
        // A recorded MP4 may predate audio being enabled on this camera.
        if offset != nil && !item.tracks.contains(where: { $0.assetTrack?.mediaType == .audio }) {
            audio.available = false
        }
        updateAudio()
        if playing && !interrupted { player.play() }
        let displayDeadline = ContinuousClock.now.advanced(by: .seconds(10))
        while layer?.isReadyForDisplay != true {
            guard item.status != .failed, ContinuousClock.now < displayDeadline else { throw URLError(.timedOut) }
            try await Task.sleep(for: .milliseconds(60))
        }
        try Task.checkCancellation()
        state = .ready
        var lastTime = player.currentTime().seconds
        var stalledSince = ContinuousClock.now
        while true {
            try await Task.sleep(for: .milliseconds(500))
            try Task.checkCancellation()
            guard item.status != .failed else { throw URLError(.cannotDecodeContentData) }
            let elapsed = player.currentTime().seconds
            if interrupted || !playing || (elapsed.isFinite && elapsed != lastTime) {
                stalledSince = .now
            } else if stalledSince.duration(to: .now) > .seconds(12) {
                throw URLError(.timedOut)
            }
            lastTime = elapsed
            if let segment, elapsed.isFinite, playing {
                let instant = segment.start.addingTimeInterval(max(0, elapsed.rounded(.down)))
                if instant != position { position = instant }
            }
        }
    }

    func togglePlay() {
        playing.toggle()
        if playing { player.play() } else { player.pause() }
    }

    func refreshOutput(talking: Bool) {
        let available = !AVAudioSession.sharedInstance().currentRoute.outputs.isEmpty
        guard audio.hasOutput != available else { return }
        audio.hasOutput = available
        if !talking && state == .ready { updateAudio() }
    }

    func toggleSpeaker() {
        guard audio.canListen, !interrupted, state == .ready else { return }
        audio.muted = audioActive
        updateAudio()
    }

    func updateAudio(suspended: Bool = false) {
        let listen = audio.enabled && !suspended && !interrupted
        if audioActive && listen { return }
        let session = AVAudioSession.sharedInstance()
        player.isMuted = true
        if !listen {
            if audioActive { try? session.setActive(false, options: .notifyOthersOnDeactivation) }
            audioActive = false
        } else {
            do {
                try session.setCategory(.playback, mode: .moviePlayback)
                try session.setActive(true)
                audioActive = true
                player.isMuted = false
            } catch {
                player.isMuted = true
            }
        }
    }

    private func clearItem() {
        player.pause()
        player.replaceCurrentItem(with: nil)
        segment = nil
    }

    func stop() {
        work?.cancel()
        interrupted = false
        work = nil
        clearItem()
        updateAudio(suspended: true)
        state = .loading
    }
}
