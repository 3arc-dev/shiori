# Approval insight design

## Observed behavior

Both reviewers validate a numeric confidence in [0,1] and discard it. Confidence describes certainty about the decision. A confident request for human review can concern a dangerous operation. Neither reviewer reports severity. The session reviewer supplies a summary and reason, reads the Mac language preference for output only and includes global then project notes. The HTTP reviewer uses a separate short system message and omits notes. Manual events already carry localized fallback reasons. Static matches have their own history.

## Proposed behavior

* Request an independent low, medium or high risk rating with explicit anchors in both contracts. Validate any supplied rating, tolerate absent ratings from existing providers and leave approval thresholds and allow categories intact. Show confidence and available risk on pending Mac cards and popups beside the explanation. Preserve zero. Explain below-threshold allows separately. Never infer ratings for invalid replies, timeouts, exclusions, secret blocks or rule matches. Keep the existing rule history and explicit manual reasons.
* Carry optional confidence and risk through permission events and session RPC to Swift. Keep audit records free of raw responses. Preserve secret checks and existing HTTP confidentiality constraints. Display sanitized session reasons and fixed HTTP fallback explanations. Do not include operation data in settings.
* Share English and Japanese template resources between Go and Swift. Select by resolved Mac display language for preview and live requests. Show the active read-only template in a disclosure with placeholders for policy notes and operation JSON. Explain global then project append order. Keep HTTP operation JSON in the user message. Check consent implications before changing HTTP notes transmission.
* Verify strict parsing, threshold behavior, localized request construction, event propagation and Swift presentation. Run Go and Mac suites and app build. Include synthetic before/after examples in the PR.

## Scope

The preference is machine-local. Other clients may ignore the new optional metadata. No model calls for static decisions or new authorization paths are planned.

## Review decisions

Risk is informational only. Separate successful HTTP asks, low confidence, invalid replies and timeout with localized fixed messages. HTTP continues to omit custom notes and settings must explain that. Share every fixed instruction including language and delimiters and test both languages and effective presets. Cover zero confidence, high-confidence high-risk asks, omitted and invalid risk, threshold fallback and secret suppression.
