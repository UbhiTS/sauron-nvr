import SwiftUI

@main
@MainActor
struct SauronApp: App {
    @Environment(\.scenePhase) private var phase
    @AppStorage("serverAddress") private var address = ""

    var body: some Scene {
        WindowGroup {
            Group {
                if let base = try? SauronAPI.parseAddress(address), !address.isEmpty {
                    CameraGrid(api: SauronAPI(baseURL: base))
                        .id(base)
                } else {
                    ConnectionView()
                }
            }
            .preferredColorScheme(.dark)
            .tint(Brand.amber)
            .privacyScreen(phase != .active)
        }
    }
}

enum Brand {
    static let background = Color(red: 0.036, green: 0.042, blue: 0.054)
    static let panel = Color(red: 0.09, green: 0.102, blue: 0.125)
    static let amber = Color(red: 1, green: 0.68, blue: 0.25)
    static let online = Color(red: 0.28, green: 0.83, blue: 0.65)
}

extension View {
    func privacyScreen(_ hidden: Bool) -> some View {
        overlay {
            if hidden {
                ZStack {
                    Brand.background.ignoresSafeArea()
                    Image("TitaniumEye").resizable().frame(width: 76, height: 76)
                }
                .accessibilityHidden(true)
            }
        }
    }
}

@MainActor
struct ConnectionView: View {
    @AppStorage("serverAddress") private var address = ""
    @AppStorage(CameraAudio.startWithSoundKey) private var startWithSound = true
    @Environment(\.dismiss) private var dismiss
    @State private var input = ""
    @State private var failure: String?
    @State private var pending: Task<Void, Never>?
    @FocusState private var focused: Bool

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 22) {
                    Image("TitaniumEye")
                        .resizable().aspectRatio(contentMode: .fit)
                        .frame(width: 95, height: 95)
                        .accessibilityHidden(true)
                    VStack(spacing: 8) {
                        Text("Sauron").font(.largeTitle.bold())
                        Text("Connect to your recorder on your home Wi-Fi.")
                            .multilineTextAlignment(.center)
                            .foregroundStyle(.secondary)
                    }

                    VStack(alignment: .leading, spacing: 9) {
                        Text("Recorder address").font(.subheadline.weight(.semibold))
                        TextField("nvr.local:8090", text: $input)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .keyboardType(.URL).submitLabel(.go)
                            .focused($focused)
                            .onSubmit(connect)
                            .padding(15)
                            .background(Brand.panel, in: RoundedRectangle(cornerRadius: 13))
                            .accessibilityLabel("Recorder address")
                            .disabled(pending != nil)
                        Text("Enter the host name or IP address. The default port is 8090.")
                            .font(.footnote).foregroundStyle(.secondary)
                    }
                    if let failure {
                        Text(failure).font(.callout).foregroundStyle(.orange)
                            .accessibilityLabel("Connection failed. " + failure)
                    }
                    Button(action: connect) {
                        HStack {
                            if pending != nil { ProgressView().tint(.black) }
                            Text(pending == nil ? "Connect" : "Connecting…").fontWeight(.bold)
                        }
                        .frame(maxWidth: .infinity, minHeight: 38)
                    }
                    .buttonStyle(.borderedProminent)
                    .foregroundStyle(.black)
                    .disabled(input.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || pending != nil)
                    VStack(alignment: .leading, spacing: 8) {
                        Toggle("Start single-camera views with sound", isOn: $startWithSound)
                            .font(.subheadline.weight(.semibold))
                        Text("Applies when you open a camera or switch with the arrows. The speaker button changes only the current view.")
                            .font(.footnote).foregroundStyle(.secondary)
                    }
                    .padding(15)
                    .background(Brand.panel, in: RoundedRectangle(cornerRadius: 13))
                    if !address.isEmpty {
                        Button("Forget recorder", role: .destructive) {
                            pending?.cancel()
                            address = ""
                        }
                    }
                    Text("Sauron NVR  \(Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "")")
                        .font(.caption.monospacedDigit()).foregroundStyle(.tertiary)
                }
                .padding(.horizontal, 26).padding(.vertical, 32)
                .frame(maxWidth: 480)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Brand.background.ignoresSafeArea())
            .toolbar {
                if !address.isEmpty {
                    ToolbarItem(placement: .cancellationAction) {
                        Button(pending == nil && input == address ? "Done" : "Cancel") {
                            pending?.cancel()
                            dismiss()
                        }
                    }
                }
            }
        }
        .onAppear { input = address }
        .onDisappear { pending?.cancel(); pending = nil }
    }

    @MainActor private func connect() {
        guard pending == nil else { return }
        focused = false
        failure = nil
        guard let url = try? SauronAPI.parseAddress(input) else {
            failure = "Check the address. Leave out passwords, paths and query strings."
            return
        }
        pending = Task {
            defer { pending = nil }
            do {
                _ = try await SauronAPI(baseURL: url).cameras()
                try Task.checkCancellation()
                if !address.isEmpty { dismiss() }
                address = url.absoluteString
            } catch {
                guard !Task.isCancelled else { return }
                failure = "Couldn’t reach Sauron. Check Wi-Fi, the recorder address and Local Network access in Settings."
            }
        }
    }
}
