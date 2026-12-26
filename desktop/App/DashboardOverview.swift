import Foundation
import SwiftUI
import TemperCore

struct DashboardOverview: View {
    let data: Snapshot
    @Binding var repo: String?

    var body: some View {
        metricsGrid(data)
        operationsSection(data)
        automationSection(data)
        repoOverviewSection(data)
        let workers = data.workers(for: repo)
        if !workers.isEmpty {
            workerSection(workers)
        }
    }

    /// Fleet counts, or the selected repository's counts when filtered.
    private func metricsGrid(_ data: Snapshot) -> some View {
        Grid(horizontalSpacing: 12) {
            GridRow {
                metric("Open PRs", data.pullRequests(in: repo).count, note: repo ?? "All repositories")
                metric("In review", data.issues(data.inReview, in: repo).count, note: repo == nil ? "All repositories" : "Linked issues")
                metric("In progress", data.issues(data.inProgress, in: repo).count, note: repo == nil ? "All repositories" : "Linked issues")
                metric("Completed · 24h", data.completedLast24h, note: "Team-scoped Linear counts")
            }
        }
    }

    private func repoOverviewSection(_ data: Snapshot) -> some View {
        section("Repositories") {
            Text("Add or remove repositories in Settings. Sync now watches that list.")
                .font(.caption).foregroundStyle(.secondary)
            if data.repoSummaries().isEmpty {
                empty("No enrolled repositories in this snapshot.")
            }
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 220), spacing: 10)], spacing: 10) {
                ForEach(data.repoSummaries(), id: \.name) { summary in
                    Button {
                        repo = summary.name
                    } label: {
                        VStack(alignment: .leading, spacing: 6) {
                            HStack {
                                Text(verbatim: summary.name).font(.body.bold()).lineLimit(1)
                                Spacer()
                                if data.activeRepo?.caseInsensitiveCompare(summary.name) == .orderedSame {
                                    Text("active").font(.caption2.bold()).padding(.horizontal, 6).padding(.vertical, 2)
                                        .background(.blue.opacity(0.15), in: Capsule())
                                }
                            }
                            Text(verbatim: "\(summary.openPRCount) open PR\(summary.openPRCount == 1 ? "" : "s")")
                                .font(.caption.monospaced()).foregroundStyle(.secondary)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(12)
                        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }

    private func metric(_ title: String, _ count: Int, note: String? = nil) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.callout).foregroundStyle(.secondary)
            Text(count, format: .number).font(.system(size: 30, weight: .semibold)).monospacedDigit()
            Text(note ?? " ").font(.caption).foregroundStyle(.secondary).accessibilityHidden(note == nil)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
        .accessibilityElement(children: .combine)
    }

    /// operationsSection renders the read-only, time-windowed operations
    /// rollup from the snapshot (`temper vcto sync --operations`). Missing
    /// sources, stale observations and unknown costs are shown explicitly.
    @ViewBuilder
    private func operationsSection(_ data: Snapshot) -> some View {
        section("Operations") {
            if let ops = data.operations {
                VStack(alignment: .leading, spacing: 8) {
                    HStack(spacing: 8) {
                        Text(verbatim: "Last \(operationWindowLabel(ops.windowSeconds))")
                            .font(.caption.bold()).foregroundStyle(.secondary)
                        if ops.stale {
                            Label("stale source data", systemImage: "exclamationmark.triangle")
                                .labelStyle(.titleAndIcon)
                                .font(.caption).foregroundStyle(.orange)
                        }
                    }
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 170), spacing: 10)], spacing: 10) {
                        operationMetric("Queue", "\(ops.queue.depth)", note: operationQueueNote(ops.queue))
                        operationMetric("Active claims", "\(ops.activeClaims)", note: "held in dispatch ledger")
                        operationMetric("Distinct PRs", "\(ops.distinctPrs)", note: "in window or queued")
                        operationMetric("Runs", "\(ops.runs.total)", note: operationOutcomesNote(ops.runs))
                        operationMetric("Reports", "\(ops.reports.available) / \(ops.reports.available + ops.reports.missing)", note: "available / completed reviews")
                        operationMetric("Median latency", operationDurationText(ops.latency.medianSeconds), note: ops.latency.p95Seconds.map { "p95 \(operationDurationText($0)) · \(ops.latency.samples) samples" } ?? "\(ops.latency.samples) samples")
                        operationMetric("Worker utilization", operationUtilizationText(ops.utilization), note: operationUtilizationNote(ops.utilization))
                        operationMetric("Observed cost", operationCostValue(ops.observedCost), note: operationCostNote(ops.observedCost))
                    }
                    VStack(alignment: .leading, spacing: 3) {
                        Text(verbatim: operationSourceLine("Watch", ops.sources.watch))
                        Text(verbatim: operationSourceLine("Ledger", ops.sources.ledger))
                        Text(verbatim: operationSourceLine("Runs", ops.sources.runs))
                    }
                    .font(.caption2.monospaced())
                    .foregroundStyle(.secondary)
                }
            } else {
                empty("No operations metrics in this snapshot. Run temper vcto sync --operations with a watch checkpoint and run store.")
            }
        }
    }

    /// automationSection renders the VCTO automation rollup from the
    /// snapshot (verified merges journaled in the ledger, held claims per
    /// worker, active pauses). Read-only: pause/resume lives in the control
    /// section above, backed by the same ledger.
    @ViewBuilder
    private func automationSection(_ data: Snapshot) -> some View {
        section("Automation") {
            if let automation = data.automation {
                VStack(alignment: .leading, spacing: 8) {
                    if !automation.merges.isEmpty {
                        Text("Recent verified merges").font(.caption.bold()).foregroundStyle(.secondary)
                        ForEach(automation.merges) { merge in
                            HStack(spacing: 8) {
                                Text(verbatim: merge.id).font(.caption.monospaced())
                                Text(verbatim: String(merge.mergeCommit.prefix(8))).font(.caption2.monospaced()).foregroundStyle(.secondary)
                                Text(merge.at, style: .relative).font(.caption2).foregroundStyle(.secondary)
                            }
                        }
                    }
                    if !automation.heldClaims.isEmpty {
                        Text("Held claims").font(.caption.bold()).foregroundStyle(.secondary)
                        ForEach(automation.heldClaims) { claims in
                            HStack(spacing: 8) {
                                Text(verbatim: claims.worker).font(.caption.monospaced())
                                Text(verbatim: "\(claims.held) held").font(.caption)
                                if let age = claims.oldestAgeSeconds, age > 0 {
                                    Text(verbatim: "oldest \(age / 60)m").font(.caption2).foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    if !automation.pauses.isEmpty {
                        Text("Active pauses").font(.caption.bold()).foregroundStyle(.secondary)
                        ForEach(automation.pauses) { pause in
                            HStack(spacing: 8) {
                                Text(verbatim: "\(pause.scope) · \(pause.target)").font(.caption.monospaced())
                                Text(verbatim: pause.reason).font(.caption).foregroundStyle(.secondary)
                                Text("until \(pause.until.formatted(date: .abbreviated, time: .shortened))").font(.caption2).foregroundStyle(.secondary)
                            }
                        }
                    }
                    if automation.merges.isEmpty && automation.heldClaims.isEmpty && automation.pauses.isEmpty {
                        Text("No merges, held claims, or pauses recorded.").font(.caption).foregroundStyle(.secondary)
                    }
                }
            } else {
                empty("No automation data in this snapshot. Run temper vcto sync --operations where the ledger is reachable.")
            }
        }
    }

    private func operationMetric(_ title: String, _ value: String, note: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.callout).foregroundStyle(.secondary)
            Text(verbatim: value).font(.system(size: 22, weight: .semibold)).monospacedDigit()
            Text(verbatim: note).font(.caption).foregroundStyle(.secondary).lineLimit(2)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(10)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
    }

    private func operationWindowLabel(_ seconds: Int) -> String {
        let hours = Double(seconds) / 3600
        if hours >= 24, hours.truncatingRemainder(dividingBy: 24) == 0 { return "\(Int(hours / 24))d" }
        if hours == hours.rounded() { return "\(Int(hours))h" }
        return operationDurationText(Double(seconds))
    }

    private func operationDurationText(_ seconds: Double?) -> String {
        guard let seconds else { return "unknown" }
        let total = Int(seconds.rounded())
        if total >= 3600 { return "\(total / 3600)h \((total % 3600) / 60)m" }
        if total >= 60 { return "\(total / 60)m \(total % 60)s" }
        return "\(total)s"
    }

    private func operationQueueNote(_ queue: Snapshot.Operations.Queue) -> String {
        if queue.depth == 0 { return "empty" }
        guard let age = queue.oldestAgeSeconds else { return "oldest age unknown" }
        return "oldest \(operationDurationText(Double(age)))"
    }

    private func operationOutcomesNote(_ runs: Snapshot.Operations.Outcomes) -> String {
        "\(runs.completed) completed · \(runs.failed) failed · \(runs.cancelled) cancelled · \(runs.executing) executing"
    }

    private func operationUtilizationText(_ utilization: Snapshot.Operations.Utilization?) -> String {
        guard let utilization else { return "unavailable" }
        guard let percent = utilization.percent else { return "unknown" }
        return String(format: "%.0f%%", percent)
    }

    private func operationUtilizationNote(_ utilization: Snapshot.Operations.Utilization?) -> String {
        guard let utilization else { return "no worker inventory" }
        return "\(utilization.active)/\(utilization.capacity) · \(utilization.freshWorkers)/\(utilization.totalWorkers) fresh"
    }

    private func operationCostValue(_ cost: Snapshot.Operations.Cost) -> String {
        guard let usd = cost.observedUsd else { return "unknown" }
        return String(format: "$%.2f", usd)
    }

    private func operationCostNote(_ cost: Snapshot.Operations.Cost) -> String {
        if cost.knownRuns + cost.unknownRuns == 0 { return "no PR runs in window" }
        if cost.observedUsd != nil {
            return cost.unknownRuns == 0 ? "\(cost.knownRuns) runs observed" : "partial · \(cost.unknownRuns) unknown"
        }
        return "\(cost.unknownRuns) run\(cost.unknownRuns == 1 ? "" : "s") without observed cost"
    }

    private func operationSourceLine(_ label: String, _ source: Snapshot.Operations.Source) -> String {
        guard source.present else { return "\(label): unavailable" }
        let timestamp = source.observedAt?.formatted(date: .abbreviated, time: .shortened) ?? "no timestamp"
        return "\(label): \(timestamp)\(source.stale ? " · stale" : "")"
    }

    /// workerSection renders the worker/quota health rollup when the snapshot
    /// carries a `workers` array (supplied via `temper vcto sync --workers`).
    private func workerSection(_ workers: [Snapshot.Worker]) -> some View {
        section("Workers") {
            ForEach(workers) { worker in
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 8) {
                        Text(verbatim: worker.id).font(.body.bold())
                        Text(verbatim: "·").foregroundStyle(.secondary)
                        Text(verbatim: "\(worker.agent)/\(worker.provider)").foregroundStyle(.secondary)
                        if !worker.fresh {
                            Label("stale", systemImage: "exclamationmark.triangle")
                                .labelStyle(.titleAndIcon).font(.caption).foregroundStyle(.orange)
                        }
                        if let pausedUntil = worker.pausedUntil {
                            Label("paused until \(pausedUntil.formatted(date: .omitted, time: .shortened))", systemImage: "pause.circle")
                                .labelStyle(.titleAndIcon).font(.caption).foregroundStyle(.secondary)
                        }
                    }
                    HStack(spacing: 12) {
                        Text(verbatim: "capacity \(worker.active)/\(worker.capacity)")
                            .help("Active may include scoped live IDE sessions when sync used --workers and --checkout")
                        if let pct = worker.remainingPercent {
                            Text(verbatim: "quota \(pct)%")
                                .foregroundStyle(pct < 20 ? .red : pct < 50 ? .orange : .secondary)
                            if let reset = worker.resetsAt {
                                Text(verbatim: "resets \(reset.formatted(date: .omitted, time: .shortened))").foregroundStyle(.secondary)
                            }
                        }
                        Text(verbatim: "roles: " + worker.roles.joined(separator: ", ")).foregroundStyle(.secondary)
                    }
                    .font(.caption.monospaced())
                }
            }
        }
    }
}
