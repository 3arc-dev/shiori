import AppKit
import SwiftUI

public final class FocusableSearchTextField: NSTextField {
    var onFocusChange: (Bool) -> Void = { _ in }

    public override func becomeFirstResponder() -> Bool {
        guard super.becomeFirstResponder() else { return false }
        onFocusChange(true)
        return true
    }

    public override func textDidEndEditing(_ notification: Notification) {
        super.textDidEndEditing(notification)
        onFocusChange(false)
    }

    public var shouldAutoFocus = true

    public override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        guard shouldAutoFocus, window != nil else { return }
        requestFocus()
    }

    public func requestFocus() {
        let focusNow: @Sendable () -> Void = { [weak self] in
            MainActor.assumeIsolated {
                guard let self, let window = self.window else { return }
                if window.firstResponder !== self.currentEditor() {
                    window.makeKey()
                    window.makeFirstResponder(self)
                }
            }
        }
        DispatchQueue.main.async(execute: focusNow)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05, execute: focusNow)
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.15, execute: focusNow)
    }
}

public struct PopoverSearchField: NSViewRepresentable {
    @Binding public var text: String
    public let placeholder: String
    public let focusTrigger: Int
    private let onFocusChange: (Bool) -> Void
    private let tabMovesSelection: Bool
    public let onMoveDown: () -> Void
    public let onMoveUp: () -> Void
    public let onSubmit: () -> Void
    public let onCancel: () -> Void

    public init(
        text: Binding<String>,
        placeholder: String,
        focusTrigger: Int,
        tabMovesSelection: Bool = false,
        onFocusChange: @escaping (Bool) -> Void = { _ in },
        onMoveDown: @escaping () -> Void,
        onMoveUp: @escaping () -> Void,
        onSubmit: @escaping () -> Void,
        onCancel: @escaping () -> Void
    ) {
        self._text = text
        self.placeholder = placeholder
        self.focusTrigger = focusTrigger
        self.onFocusChange = onFocusChange
        self.tabMovesSelection = tabMovesSelection
        self.onMoveDown = onMoveDown
        self.onMoveUp = onMoveUp
        self.onSubmit = onSubmit
        self.onCancel = onCancel
    }

    public func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    public func makeNSView(context: Context) -> FocusableSearchTextField {
        let field = FocusableSearchTextField()
        context.coordinator.monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) {
            [weak field, weak coordinator = context.coordinator] event in
            guard let field, let coordinator, let window = field.window, event.window === window,
                  let editor = field.currentEditor() as? NSTextView, window.firstResponder === editor,
                  !editor.hasMarkedText() else { return event }
            return coordinator.handleKeyDown(event) ? nil : event
        }
        field.onFocusChange = onFocusChange
        field.placeholderString = placeholder
        field.isEditable = true
        field.isSelectable = true
        field.isBordered = false
        field.drawsBackground = false
        field.focusRingType = .none
        field.font = NSFont.systemFont(ofSize: NSFont.smallSystemFontSize + 1)
        field.lineBreakMode = .byTruncatingTail
        field.usesSingleLineMode = true
        field.delegate = context.coordinator
        field.stringValue = text
        context.coordinator.lastKnownText = text
        return field
    }

    public func updateNSView(_ nsView: FocusableSearchTextField, context: Context) {
        context.coordinator.parent = self
        nsView.placeholderString = placeholder
        if text != context.coordinator.lastKnownText {
            context.coordinator.lastKnownText = text
            if let editor = nsView.currentEditor() as? NSTextView, editor.hasMarkedText() {
                editor.unmarkText()
            }
            if nsView.stringValue != text {
                nsView.stringValue = text
            }
        }
        if context.coordinator.lastFocusTrigger != focusTrigger {
            context.coordinator.lastFocusTrigger = focusTrigger
            nsView.requestFocus()
        }
    }

    public static func dismantleNSView(_ view: FocusableSearchTextField, coordinator: Coordinator) {
        if let monitor = coordinator.monitor { NSEvent.removeMonitor(monitor) }
    }

    public final class Coordinator: NSObject, NSTextFieldDelegate {
        var monitor: Any?
        var parent: PopoverSearchField
        var lastFocusTrigger = -1
        var lastKnownText: String

        @MainActor
        init(_ parent: PopoverSearchField) {
            self.parent = parent
            self.lastKnownText = parent.text
        }

        @MainActor
        func handleKeyDown(_ event: NSEvent) -> Bool {
            switch Keymap.current.action("picker", KeyStroke(event)) {
            case "next",
                 "nextSession" where parent.tabMovesSelection: parent.onMoveDown()
            case "previous",
                 "previousSession" where parent.tabMovesSelection: parent.onMoveUp()
            case "select":
                if !event.isARepeat { parent.onSubmit() }
            case "cancel": parent.onCancel()
            default: return false
            }
            return true
        }

        public func controlTextDidChange(_ obj: Notification) {
            guard let field = obj.object as? NSTextField else { return }
            let current = field.stringValue
            lastKnownText = current
            if parent.text != current {
                parent.text = current
            }
        }

        public func control(_ control: NSControl, textView: NSTextView, doCommandBy commandSelector: Selector) -> Bool {
            guard NSApp.currentEvent?.type != .keyDown, !textView.hasMarkedText() else { return false }
            switch commandSelector {
            case #selector(NSResponder.moveDown(_:)),
                 #selector(NSResponder.insertTab(_:)) where parent.tabMovesSelection:
                parent.onMoveDown()
                return true
            case #selector(NSResponder.moveUp(_:)),
                 #selector(NSResponder.insertBacktab(_:)) where parent.tabMovesSelection:
                parent.onMoveUp()
                return true
            case #selector(NSResponder.insertNewline(_:)):
                parent.onSubmit()
                return true
            case #selector(NSResponder.cancelOperation(_:)):
                parent.onCancel()
                return true
            default:
                return false
            }
        }
    }
}
