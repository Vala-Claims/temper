import Charts
import SwiftUI
import TemperCore

struct DashboardTimeline: View {
    let historySeries: HistorySeries?
    @Binding var historyWindow: String
    @Binding var historyCycle: String
    let historyNote: String?
    let historyBusy: Bool
    let historyReload: () -> Void

    /// Renders the factory's trend charts from the ledger's
    /// stored history facts (`temper vcto sync --history`). It needs the
    /// enrolled scope, which the snapshot file carries once a current CLI
    /// has run sync at least once — an older snapshot renders an honest
    /// note instead of an empty chart. The burndown is total open backlog
    /// over time; the sparkline is new tickets per point and omits points
    /// whose new-24h count is unknowable, saying so.
    var body: some View {
        section("Timeline") {
            VStack(alignment: .leading, spacing: 10) {
                Picker("Window", selection: $historyWindow) {
                    Text("24h").tag("24h")
                    Text("48h").tag("48h")
                    Text("7d").tag("168h")
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .fixedSize()
                .disabled(historyBusy)
                .onChange(of: historyWindow) { _, _ in
                    historyReload()
                }
                if !historyCycleNames.isEmpty {
                    Picker("Cycle", selection: $historyCycle) {
                        Text("All").tag("All")
                        ForEach(historyCycleNames, id: \.self) { name in
                            Text(verbatim: name).tag(name)
                        }
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .fixedSize()
                    .disabled(historyBusy)
                }
                Text(historyWindowCaption)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                if let note = historyNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange)
                }
                if historyBusy {
                    Text("Loading history…").font(.caption).foregroundStyle(.secondary)
                } else if historySeries != nil {
                    if historyPoints.isEmpty {
                        empty("No history yet — run temper vcto sync (live) to record fact rows.")
                    } else {
                        backlogChart(historyPoints)
                        pipelineChart(historyPoints)
                        newTicketChart(historyPoints)
                        if let latest = historyPoints.last {
                            Text(verbatim: historyFooter(latest))
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                        }
                    }
                }
            }
        }
        .task { historyReload() }
    }

    /// The picker asks for a window, but every stored sample currently sits
    /// inside a few minutes. An autoscaled axis hides that, so every chart
    /// is drawn across the full selected window.
    private var historyDomain: ClosedRange<Date> {
        let end = Date()
        return end.addingTimeInterval(-historyDuration)...end
    }

    private var historyDuration: TimeInterval {
        switch historyWindow {
        case "24h": return 24 * 3600
        case "168h": return 7 * 24 * 3600
        default: return 48 * 3600
        }
    }

    /// Distinct cycle names on the stored rows, sorted, for the cycle filter.
    private var historyCycleNames: [String] {
        guard let series = historySeries else { return [] }
        var seen: [String] = []
        for fact in series.series {
            let name = (fact.cycle ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if !name.isEmpty && !seen.contains(name) { seen.append(name) }
        }
        return seen.sorted()
    }

    /// The rows the charts draw: the selected window's series, narrowed to the
    /// picked cycle. "All" keeps every row, so the 24h/48h/7d numbers stand.
    private var historyPoints: [HistoryFact] {
        guard let series = historySeries else { return [] }
        if historyCycle == "All" { return series.series }
        return series.series.filter { ($0.cycle ?? "") == historyCycle }
    }

    private var historyWindowCaption: String {
        let label: String
        switch historyWindow {
        case "24h": label = "24 hours"
        case "168h": label = "7 days"
        default: label = "48 hours"
        }
        let points = historyPoints
        guard !points.isEmpty else {
            return "Axis is the last \(label)."
        }
        let scope = historyCycle == "All" ? "" : " · cycle \(historyCycle)"
        let span = points[points.count - 1].generatedAt.timeIntervalSince(points[0].generatedAt)
        if span < historyDuration * 0.5 {
            return "Axis is the last \(label)\(scope). \(points.count) samples span less than that, so 24h, 48h, and 7d share the same points until older syncs exist."
        }
        return "\(points.count) samples in the last \(label)\(scope)."
    }

    private func historyXAxis() -> some AxisContent {
        AxisMarks(values: .automatic(desiredCount: 4)) { _ in
            AxisGridLine()
            AxisValueLabel(format: historyWindow == "168h" ? .dateTime.month().day() : .dateTime.hour().minute())
        }
    }

    private func backlogChart(_ rows: [HistoryFact]) -> some View {
        let points = rows.map { fact in
            ChartPoint(id: fact.generatedAt, at: fact.generatedAt, backlog: fact.backlogTotal, new24: fact.new24h)
        }
        return VStack(alignment: .leading, spacing: 2) {
            Text("Backlog").font(.caption.bold())
            Text("Open Linear issues at each sync.").font(.caption2).foregroundStyle(.secondary)
            Chart(points) {
                AreaMark(x: .value("Time", $0.at), y: .value("Backlog", $0.backlog))
                    .foregroundStyle(.blue.opacity(0.12))
                    .interpolationMethod(.monotone)
                LineMark(x: .value("Time", $0.at), y: .value("Backlog", $0.backlog))
                    .foregroundStyle(.blue)
                    .interpolationMethod(.monotone)
            }
            .chartXScale(domain: historyDomain)
            .chartXAxis { historyXAxis() }
            .chartYAxis { AxisMarks(values: .automatic(desiredCount: 3)) }
            .frame(height: 120)
        }
    }

    /// Pipeline counts share a scale. Backlog is hundreds of issues and would
    /// flatten these onto the axis if they shared a chart.
    private func pipelineChart(_ rows: [HistoryFact]) -> some View {
        let points = rows.flatMap { fact in
            [
                PipelinePoint(at: fact.generatedAt, series: "In review", value: fact.inReview),
                PipelinePoint(at: fact.generatedAt, series: "In progress", value: fact.inProgress),
                PipelinePoint(at: fact.generatedAt, series: "Open PRs", value: fact.openPrs),
                PipelinePoint(at: fact.generatedAt, series: "Completed · 24h", value: fact.completed24h),
            ]
        }
        return VStack(alignment: .leading, spacing: 2) {
            Text("Pipeline").font(.caption.bold())
            Text("In review, in progress, open pull requests, and issues completed in the 24 hours before each sync.").font(.caption2).foregroundStyle(.secondary)
            Chart(points) {
                LineMark(x: .value("Time", $0.at), y: .value("Count", $0.value), series: .value("Series", $0.series))
                    .foregroundStyle(by: .value("Series", $0.series))
                    .interpolationMethod(.monotone)
            }
            .chartForegroundStyleScale([
                "In review": Color.orange,
                "In progress": Color.purple,
                "Open PRs": Color.teal,
                "Completed · 24h": Color.secondary,
            ])
            .chartLegend(position: .bottom, alignment: .leading, spacing: 8)
            .chartXScale(domain: historyDomain)
            .chartXAxis { historyXAxis() }
            .chartYAxis { AxisMarks(values: .automatic(desiredCount: 3)) }
            .frame(height: 160)
        }
    }

    private func newTicketChart(_ rows: [HistoryFact]) -> some View {
        let known = rows.compactMap { fact -> NewTicketPoint? in
            guard let new24 = fact.new24h else { return nil }
            return NewTicketPoint(id: fact.generatedAt, at: fact.generatedAt, count: new24)
        }
        return VStack(alignment: .leading, spacing: 2) {
            Text("New tickets").font(.caption.bold())
            Text("Each bar is issues created in the 24 hours before that sync, not tickets opened at that minute.").font(.caption2).foregroundStyle(.secondary)
            Chart(known) {
                BarMark(x: .value("Time", $0.at), y: .value("New · 24h", $0.count))
                    .foregroundStyle(.green.opacity(0.8))
            }
            .chartXScale(domain: historyDomain)
            .chartXAxis { historyXAxis() }
            .chartYAxis { AxisMarks(values: .automatic(desiredCount: 2)) }
            .frame(height: 72)
            if known.count < rows.count {
                Text("New · 24h is unknown for some points (issues without creation timestamps); those bars are omitted.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }
    }

    private func historyFooter(_ fact: HistoryFact) -> String {
        var parts = ["backlog \(fact.backlogTotal)", "open PRs \(fact.openPrs)", "in review \(fact.inReview)", "in progress \(fact.inProgress)", "completed-24h \(fact.completed24h)"]
        if let new24 = fact.new24h { parts.append("new-24h \(new24)") }
        if let cycle = fact.cycle, !cycle.isEmpty { parts.append("cycle \(cycle)") }
        if let byRepo = fact.openPrsByRepo, !byRepo.isEmpty {
            let breakdown = byRepo.keys.sorted().map { key in "\(key): \(byRepo[key] ?? 0)" }.joined(separator: ", ")
            parts.append("open PRs by repo [\(breakdown)]")
        }
        parts.append("at \(fact.generatedAt.formatted(date: .abbreviated, time: .shortened))")
        return parts.joined(separator: " · ")
    }
}

/// ChartPoint is one burndown point: a fact row projected for the backlog
/// chart.
private struct ChartPoint: Identifiable {
    let id: Date
    let at: Date
    let backlog: Int
    let new24: Int?
}

/// NewTicketPoint is a fact row with a known new-24h count; points without
/// one are omitted from the sparkline honestly.
private struct NewTicketPoint: Identifiable {
    let id: Date
    let at: Date
    let count: Int
}

/// PipelinePoint is one labeled count on the pipeline chart.
private struct PipelinePoint: Identifiable {
    var id: String { "\(series)-\(at.timeIntervalSinceReferenceDate)" }
    let at: Date
    let series: String
    let value: Int
}
