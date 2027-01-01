import SwiftUI
import UIKit

@MainActor
struct CameraGrid: View {
    let api: SauronAPI
    @AppStorage("gridColumns") private var columns = 2
    @Environment(\.scenePhase) private var phase
    @State private var cameras: [Camera] = []
    @State private var opened: Camera?
    @State private var settings = false
    @State private var error = false
    @State private var received = false
    @State private var refreshID = UUID()
    @State private var requestID = UUID()

    private var active: Bool { phase == .active && opened == nil && !settings }
    private var online: Int { cameras.filter(\.online).count }

    var body: some View {
        NavigationStack {
            ScrollView {
                if cameras.isEmpty {
                    emptyState.padding(.top, 90)
                } else {
                    if error {
                        Label("Recorder unavailable. Showing last known cameras.", systemImage: "wifi.exclamationmark")
                            .font(.footnote).foregroundStyle(Brand.amber)
                            .padding(.horizontal)
                    }
                    LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 9),
                                            count: min(3, max(1, columns))), spacing: 12) {
                        ForEach(cameras) { camera in
                            Button {
                                opened = camera
                            } label: {
                                CameraTile(camera: camera, url: api.snapshot(for: camera, width: columns == 1 ? 864 : 480),
                                           enabled: active && !error, refreshID: refreshID)
                            }
                            .buttonStyle(.plain)
                            .accessibilityHint("Opens live video and recordings")
                        }
                    }
                    .padding(.horizontal, 12).padding(.vertical, 10)
                }
            }
            .refreshable {
                await refresh()
                refreshID = UUID()
            }
            .background(Brand.background.ignoresSafeArea())
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    HStack(spacing: 9) {
                        Image("TitaniumEye").resizable().frame(width: 34, height: 34)
                            .accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: 0) {
                            Text("Sauron").font(.headline)
                            Text(error ? "Disconnected" : received ? "\(online) of \(cameras.count) online" : "Connecting…")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(error ? Brand.amber : Color.secondary)
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Picker("Grid", selection: $columns) {
                            ForEach(1...3, id: \.self) { count in
                                Text(count == 1 ? "1 column" : "\(count) columns").tag(count)
                            }
                        }
                    } label: {
                        Image(systemName: "square.grid.2x2")
                    }.accessibilityLabel("Camera layout")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button { settings = true } label: { Image(systemName: "gearshape") }
                        .accessibilityLabel("Recorder settings")
                }
            }
            .toolbarBackground(Brand.background, for: .navigationBar)
            .toolbarBackground(.visible, for: .navigationBar)
            .navigationBarTitleDisplayMode(.inline)
        }
        .sheet(isPresented: $settings) { ConnectionView() }
        .fullScreenCover(item: $opened) { camera in
            CameraView(api: api, cameras: cameras, initialID: camera.id)
                .privacyScreen(phase != .active)
        }
        .task(id: active) {
            guard active else { return }
            while !Task.isCancelled {
                await refresh()
                do { try await Task.sleep(for: .seconds(error ? 6 : 30)) }
                catch { return }
            }
        }
    }

    @ViewBuilder private var emptyState: some View {
        if error {
            ContentUnavailableView {
                Label("Recorder unavailable", systemImage: "wifi.exclamationmark")
            } description: {
                Text("Check Wi-Fi and Local Network access. Sauron will retry automatically.")
            } actions: {
                Button("Recorder settings") { settings = true }
            }
        } else if received {
            ContentUnavailableView("No cameras", systemImage: "video.slash",
                                   description: Text("Add cameras on your recorder to see them here."))
        } else {
            VStack(spacing: 20) {
                Image("TitaniumEye").resizable().frame(width: 74, height: 74)
                ProgressView("Loading cameras")
            }
        }
    }

    @MainActor private func refresh() async {
        guard active else { return }
        let id = UUID()
        requestID = id
        do {
            let updated = try await api.cameras()
            guard !Task.isCancelled, id == requestID, active else { return }
            if updated != cameras { cameras = updated }
            received = true
            error = false
        } catch {
            guard !Task.isCancelled, id == requestID, active else { return }
            self.error = true
        }
    }
}

private struct CameraTile: View {
    let camera: Camera
    let url: URL
    let enabled: Bool
    let refreshID: UUID
    @State private var image: UIImage?
    @State private var etag: String?
    @State private var unavailable = false

    private struct Refresh: Equatable {
        let url: URL
        let enabled: Bool
        let id: UUID
    }

    private static let session: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.urlCache = nil
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.httpMaximumConnectionsPerHost = 4
        config.timeoutIntervalForRequest = 6
        config.timeoutIntervalForResource = 10
        return URLSession(configuration: config)
    }()

    var body: some View {
        VStack(spacing: 0) {
            Color.black
                .aspectRatio(16.0 / 9, contentMode: .fit)
                .overlay {
                    if let image {
                        Image(uiImage: image).resizable().scaledToFit()
                            .opacity(unavailable || !camera.online ? 0.36 : 1)
                    } else {
                        Image("TitaniumEye").resizable().frame(width: 30, height: 30)
                            .opacity(0.5)
                    }
                }
                .overlay {
                    if !camera.online || unavailable {
                        Text(camera.online ? "No preview" : "Offline")
                            .font(.caption.bold()).padding(5)
                            .background(.black.opacity(0.75), in: Capsule())
                    }
                }
            HStack(spacing: 5) {
                Circle()
                    .fill(camera.online && camera.recording && !unavailable ? Brand.online : Color.secondary)
                    .frame(width: 6, height: 6)
                    .accessibilityLabel(camera.recording && camera.online ? "Recording" : "Not recording")
                Text(camera.name).font(.subheadline.weight(.medium))
                    .lineLimit(1).minimumScaleFactor(0.75)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, 8).padding(.vertical, 9)
        }
        .background(Brand.panel, in: RoundedRectangle(cornerRadius: 13))
        .clipShape(RoundedRectangle(cornerRadius: 13))
        .overlay(RoundedRectangle(cornerRadius: 13).stroke(.white.opacity(0.08), lineWidth: 0.75))
        .accessibilityElement(children: .combine)
        .task(id: Refresh(url: url, enabled: enabled && camera.online, id: refreshID)) {
            guard enabled && camera.online else { return }
            var delay = 3
            while !Task.isCancelled {
                do {
                    var request = URLRequest(url: url)
                    if let etag, image != nil { request.setValue(etag, forHTTPHeaderField: "If-None-Match") }
                    let (bytes, response) = try await Self.session.data(for: request)
                    try Task.checkCancellation()
                    guard let http = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
                    if http.statusCode == 200, let decoded = UIImage(data: bytes) {
                        let prepared = await decoded.byPreparingForDisplay()
                        try Task.checkCancellation()
                        image = prepared ?? decoded
                        etag = http.value(forHTTPHeaderField: "ETag")
                    } else if http.statusCode != 304 || image == nil {
                        throw URLError(.cannotDecodeContentData)
                    }
                    unavailable = false
                    delay = 3
                } catch {
                    guard !Task.isCancelled else { return }
                    unavailable = true
                    delay = min(24, delay * 2)
                }
                do { try await Task.sleep(for: .seconds(delay)) }
                catch { return }
            }
        }
        .onChange(of: url) { _, _ in etag = nil }
    }
}
