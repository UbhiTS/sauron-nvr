import SwiftUI

/// The visible window moves independently of playback. Only a tap commits a seek.
struct RecordingTimeline: View {
    let day: Date
    let cursor: Date
    let live: Bool
    let spans: [RecordingSpan]
    let seek: (Date) -> Void
    let tint: Color

    @State private var origin: TimeInterval?
    @State private var duration: TimeInterval = 3600
    @GestureState private var translation: CGFloat = 0
    @GestureState private var pinch: MagnifyGesture.Value? = nil

    private var midnight: Date { Calendar.current.startOfDay(for: day) }
    private var length: TimeInterval {
        Calendar.current.dateInterval(of: .day, for: day)?.duration ?? 86400
    }
    private var position: TimeInterval { cursor.timeIntervalSince(midnight) }

    private func window(scale: CGFloat = 1, anchor: CGFloat = 0.5, shift: CGFloat = 0)
        -> (start: TimeInterval, span: TimeInterval) {
        let span = min(length, max(60, duration / max(0.01, Double(scale))))
        let base = origin ?? (position - duration * (live ? 0.95 : 0.7))
        let left = min(max(0, base), max(0, length - duration))
        let start = left + (duration - span) * Double(anchor) - span * Double(shift)
        return (min(max(0, start), length - span), span)
    }

    private func zoom(_ scale: CGFloat, anchor: CGFloat = 0.5) {
        let next = window(scale: scale, anchor: anchor)
        origin = next.start
        duration = next.span
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 6) {
                Label("Recorded", systemImage: "minus").foregroundStyle(.teal)
                Label("Motion", systemImage: "minus").foregroundStyle(tint)
                Spacer()
                Button { origin = nil } label: {
                    Image(systemName: "scope").frame(width: 34, height: 40)
                }
                .accessibilityLabel("Follow playhead")
                .disabled(origin == nil)
                Button { zoom(0.5) } label: {
                    Image(systemName: "minus.magnifyingglass").frame(width: 34, height: 40)
                }
                .accessibilityLabel("Zoom out of timeline")
                .disabled(duration >= length)
                Button { zoom(2) } label: {
                    Image(systemName: "plus.magnifyingglass").frame(width: 34, height: 40)
                }
                .accessibilityLabel("Zoom into timeline")
                .disabled(duration <= 60)
            }
            .font(.caption.weight(.semibold))
            .imageScale(.large)
            .buttonStyle(.plain)

            GeometryReader { geo in
                let width = max(1, geo.size.width)
                let focus = pinch?.startAnchor.x ?? 0.5
                let range = window(scale: pinch?.magnification ?? 1, anchor: focus,
                                   shift: pinch == nil ? translation / width : 0)
                Canvas { context, size in
                    draw(&context, size: size, start: range.start, span: range.span)
                }
                .contentShape(Rectangle())
                .gesture(DragGesture(minimumDistance: 5)
                    .updating($translation) { value, state, _ in state = value.translation.width }
                    .onEnded { value in
                        if pinch == nil { origin = window(shift: value.translation.width / width).start }
                    }
                    .exclusively(before: SpatialTapGesture().onEnded { tap in
                        let t = range.start + range.span * Double(tap.location.x / width)
                        seek(midnight.addingTimeInterval(min(length - 1, max(0, t))))
                    }))
                .simultaneousGesture(MagnifyGesture()
                    .updating($pinch) { value, state, _ in state = value }
                    .onEnded { value in zoom(value.magnification, anchor: value.startAnchor.x) })
                .accessibilityElement()
                .accessibilityLabel("Recording timeline")
                .accessibilityValue(Text(cursor, style: .time))
                .accessibilityHint("Swipe up or down to seek by fifteen seconds.")
                .accessibilityAdjustableAction { direction in
                    seek(cursor.addingTimeInterval(direction == .increment ? 15 : -15))
                }
            }
            .frame(height: 62)
        }
        .onChange(of: midnight) { origin = nil }
        .onChange(of: live) { if live { origin = nil } }
    }

    private func draw(_ context: inout GraphicsContext, size: CGSize, start: Double, span: Double) {
        let base = midnight
        let end = start + span
        func x(_ t: Double) -> CGFloat { CGFloat((t - start) / span) * size.width }
        let track = CGRect(x: 0, y: 8, width: size.width, height: 24)
        context.fill(Path(roundedRect: track, cornerRadius: 5), with: .color(.white.opacity(0.08)))
        var footage = Path(), motion = Path()
        for item in spans {
            let low = item.start.timeIntervalSince(base)
            if low >= end { break }
            let high = item.end.timeIntervalSince(base)
            if high <= start { continue }
            let left = x(max(start, low))
            let width = max(1.5, x(min(end, high)) - left)
            if item.isMotion {
                motion.addRect(CGRect(x: left, y: 10, width: width, height: 11))
            } else {
                footage.addRect(CGRect(x: left, y: 23, width: width, height: 7))
            }
        }
        context.fill(footage, with: .color(.teal))
        context.fill(motion, with: .color(tint))

        let steps: [Double] = [10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200]
        let spacing = span * 70 / Double(max(size.width, 1))
        let step = steps.first(where: { $0 >= spacing }) ?? 43200
        for t in stride(from: ceil(start / step) * step, through: end, by: step) {
            let point = x(t)
            context.fill(Path(CGRect(x: point, y: 34, width: 1, height: 5)), with: .color(.secondary))
            let date = base.addingTimeInterval(t)
            let label = step < 60
                ? date.formatted(.dateTime.minute(.twoDigits).second(.twoDigits))
                : date.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits))
            let text = Text(label).font(.caption2.monospacedDigit()).foregroundColor(.secondary)
            context.draw(text, at: CGPoint(x: min(max(point, 20), size.width - 20), y: 51))
        }
        if position >= start && position <= end {
            let px = x(position)
            context.fill(Path(CGRect(x: px - 1, y: 6, width: 2, height: 32)), with: .color(.white))
            context.fill(Path(ellipseIn: CGRect(x: px - 4, y: 1, width: 8, height: 8)), with: .color(.white))
        }
    }
}
