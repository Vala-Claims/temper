import SwiftUI
import TemperCore

struct DashboardChat: View {
    let askTranscript: [AskTurn]
    let askBusy: Bool
    let askNote: String?
    @Binding var askQuestion: String
    let askRun: () -> Void

    /// This is the read-only status chat (#85): a question runs
    /// `vcto ask`, which gathers the stores deterministically and answers
    /// over those facts with a locked read-only prompt. Refusals render
    /// verbatim; caveates are shown in orange so an answer with unread
    /// sources never reads complete. Nothing here can write — intents that
    /// need a change get the named CLI command in the answer.
    var body: some View {
        section("Orchestrator chat") {
            VStack(alignment: .leading, spacing: 8) {
                if askTranscript.isEmpty && !askBusy {
                    ContentUnavailableView(
                        "Ask the factory",
                        systemImage: "bubble.left.and.bubble.right",
                        description: Text("Read-only status questions, answered from the synced stores."))
                } else {
                    ScrollViewReader { proxy in
                        ScrollView {
                            LazyVStack(alignment: .leading, spacing: 8) {
                                ForEach(askTranscript) { turn in
                                    askUserBubble(turn.question)
                                    askAssistantBubble(turn.answer)
                                }
                                if askBusy {
                                    askPendingBubble()
                                }
                            }
                            .padding(.vertical, 2)
                        }
                        .frame(maxHeight: 260)
                        .onChange(of: askTranscript.count) { _, _ in
                            if let last = askTranscript.last {
                                withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
                            }
                        }
                        .onChange(of: askBusy) { _, _ in
                            withAnimation { proxy.scrollTo(askTranscript.last?.id, anchor: .bottom) }
                        }
                    }
                }
                HStack(spacing: 8) {
                    TextField("ask the factory a status question…", text: $askQuestion)
                        .textFieldStyle(.roundedBorder)
                        .onSubmit { askRun() }
                    Button {
                        askRun()
                    } label: {
                        Image(systemName: askBusy ? "hourglass" : "arrow.up.circle.fill")
                            .font(.title3)
                    }
                    .buttonStyle(.plain)
                    .disabled(askBusy || askQuestion.trimmingCharacters(in: .whitespaces).isEmpty)
                }
                if let note = askNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.red).lineLimit(6)
                }
                Text("Strictly read-only: the answer cites the store rows it used, and change-intents come back as the exact CLI command to run — never executed from this box.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }
    }

    private func askUserBubble(_ text: String) -> some View {
        HStack {
            Spacer(minLength: 40)
            Text(verbatim: text)
                .font(.callout)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(Color.accentColor.opacity(0.18), in: RoundedRectangle(cornerRadius: 10))
        }
    }

    private func askAssistantBubble(_ text: String) -> some View {
        HStack {
            Text(verbatim: text)
                .font(.callout)
                .textSelection(.enabled)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(.quaternary, in: RoundedRectangle(cornerRadius: 10))
            Spacer(minLength: 40)
        }
    }

    private func askPendingBubble() -> some View {
        HStack(spacing: 6) {
            ProgressView().controlSize(.small)
            Text("Gathering facts and asking…").font(.caption).foregroundStyle(.secondary)
            Spacer(minLength: 40)
        }
    }

    struct AskTurn: Identifiable {
        let id = UUID()
        let question: String
        let answer: String
    }
}

extension FactoryDashboard {
    func askRun() {
        let question = askQuestion.trimmingCharacters(in: .whitespaces)
        guard let path = temperPath() else {
            askNote = "The temper CLI was not found."
            return
        }
        var args = ["vcto", "ask", "--provider", askProvider]
        if !askModel.trimmingCharacters(in: .whitespaces).isEmpty {
            args += ["--model", askModel.trimmingCharacters(in: .whitespaces)]
        }
        if let snapshot, let teams = snapshot.enrolledTeams {
            for team in teams { args += ["--linear-team", team] }
        }
        args += ["--repo", effectiveRepo]
        args.append(question)
        askBusy = true
        askNote = nil
        Task {
            defer { askBusy = false }
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? AskAnswer.decode(data) {
                var caveated = decoded.answer
                if let caveats = decoded.caveats, !caveats.isEmpty {
                    caveated += "\n⚠︎ caveats: " + caveats.joined(separator: "; ")
                }
                caveated += "\n— \(decoded.provider)/\(decoded.model)"
                askTranscript.append(DashboardChat.AskTurn(question: question, answer: caveated))
                askQuestion = ""
                askNote = nil
            } else {
                askNote = stderr.isEmpty ? "ask did not answer. (provider reachable? check --provider/--model)" : stderr
            }
        }
    }
}
