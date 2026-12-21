import XCTest
import ShioriShared
@testable import ShioriApp

final class ArtifactReviewTests: XCTestCase {
    func testOnlyPreviewGoesToReviewer() async throws {
        let events = [
            AgentEventItem(type: "thought", text: "private"),
            AgentEventItem(type: "text", text: "Read files, "),
            AgentEventItem(type: "tool", text: "secret"),
            AgentEventItem(type: "raw", subtype: "steer", prompt: "private"),
            AgentEventItem(type: "text", text: "run shell and query MCP. 栞")
        ]
        let response = organizeTurnEvents(events).fullResponseText
        XCTAssertEqual(response, "Read files, run shell and query MCP. 栞")
        let review = try XCTUnwrap(ArtifactReview(response: response))
        XCTAssertTrue(review.prompt.hasSuffix(response))
        for finish in ["stop", "length"] {
            do {
                let result = try await review.send(model: "gpt-4.1", key: "fake") { request in
                    XCTAssertEqual(request.url?.absoluteString, "https://api.openai.com/v1/chat/completions")
                    XCTAssertEqual(request.httpMethod, "POST")
                    XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer fake")
                    let body = try JSONSerialization.jsonObject(with: XCTUnwrap(request.httpBody)) as? NSDictionary
                    XCTAssertEqual(body, ["model": "gpt-4.1", "store": false,
                                          "messages": [["role": "user", "content": review.prompt]]] as NSDictionary)
                    let data = Data(#"{"choices":[{"finish_reason":"\#(finish)","message":{"content":"Feedback"}}]}"#.utf8)
                    return (data, HTTPURLResponse(url: ArtifactReview.endpoint, statusCode: 200,
                                                  httpVersion: nil, headerFields: nil)!)
                }
                XCTAssertEqual(finish, "stop")
                XCTAssertEqual(result, "Feedback")
            } catch {
                XCTAssertEqual(finish, "length")
            }
        }
    }

    func testInvalidInputsNeverReachTransport() async throws {
        let review = try XCTUnwrap(ArtifactReview(response: "Answer"))
        for (model, key) in [("unknown", "fake"), ("gpt-4.1", ""), ("gpt-4.1", "a b"),
                             ("gpt-4.1", "a\nb"), ("gpt-4.1", "栞")] {
            do {
                _ = try await review.send(model: model, key: key) { _ in
                    XCTFail("Invalid input reached transport")
                    throw URLError(.badURL)
                }
                XCTFail("Accepted invalid input")
            } catch {}
        }
    }

    func testRejectsUnexpectedStatusAndMissingFeedback() async throws {
        let review = try XCTUnwrap(ArtifactReview(response: "Answer"))
        for (status, content) in [(302, #""Feedback""#), (401, #""Feedback""#),
                                  (200, #""""#), (200, "null")] {
            do {
                _ = try await review.send(model: "gpt-4.1", key: "fake") { _ in
                    let data = Data(#"{"choices":[{"finish_reason":"stop","message":{"content":\#(content)}}]}"#.utf8)
                    return (data, HTTPURLResponse(url: ArtifactReview.endpoint, statusCode: status,
                                                  httpVersion: nil, headerFields: nil)!)
                }
                XCTFail("Accepted status \(status) with content \(content)")
            } catch {}
        }
    }

    func testPromptLimit() throws {
        XCTAssertNil(ArtifactReview(response: "  "))
        let size = try XCTUnwrap(ArtifactReview(response: "栞")).prompt.utf8.count
        let answer = "栞" + String(repeating: "x", count: 131072 - size)
        XCTAssertNotNil(ArtifactReview(response: answer))
        XCTAssertNil(ArtifactReview(response: answer + "x"))
    }
}
