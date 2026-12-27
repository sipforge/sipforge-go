## Context

The approved architecture places composing indications in `message`. The current SIP body owns raw bytes and its media type. XML utilities define exact-count input, UTF-8, XML 1.0 and bounded XML resources.

## Goals / Non-Goals

Provide one synchronous operation per indication, with owned parsed values and identical standalone and SIP body output. Keep timing thresholds, submission, privacy and application session decisions with the caller.

## Decisions

1. Use a single value with active state, optional activity text, media hint and refresh. Optional hint presence is explicit so a received empty element is representable. XML Schema dateTime and positive integer refresh are returned as validated strings. The activity offset and arbitrary-size positive interval remain expressible without fixed machine-width conversion.
2. Emit UTF-8 XML 1.0 with the registered namespace and child order. Active uses a supplied positive refresh. Idle omits it. Validate legal XML character data before escaping. The body and standalone constructors share one encoder.
3. Parse exact counted bytes without mutating input. Match expanded namespaces and case-sensitive local names. Require one direct state and validate known options in sequence. Interpret an unknown state token as idle. Allow foreign-namespace extensions after standard fields, including mixed contents. Surface malformed XML separately from a well-formed invalid indication.
4. Reuse bounded XML resource limits for input and output. Standard-library XML tokenization is used to accept foreign mixed content and text references. Namespace declarations and expanded names must be valid in scope. Directives and external entities are outside the approved profile. Parsed strings are independently owned.
5. The typed body is an ordinary SIP body with the registered type and already-rendered XML. A bounded writer for that body checks the destination before copying exact bytes. Copying a body uses the native Body.Clone contract.

## Public API details

```go
const CompositionNamespace = "urn:ietf:params:xml:ns:im-iscomposing"
const CompositionMediaType = "application/im-iscomposing+xml"

type Composition struct {
    Active bool
    LastActive string
    MediaHint string
    HasMediaHint bool
    Refresh string
}

func BuildCompositionXML(Composition) ([]byte, error)
func BuildCompositionBody(Composition) (*sip.Body, error)
func ParseComposition(src []byte) (Composition, error)
func WriteCompositionBody(dst []byte, body *sip.Body) (int, error)
```

Empty LastActive and Refresh denote omission. Refresh is positive decimal seconds. A parse returns all fields and allows callers to use only the fields they need. Syntax errors identify the existing lexical XML error family and semantic failures identify an invalid indication. Both result ownership and queue independence use normal Go values.

## Verification

Exercise prefixed and default bindings, direct child order, XML escaping, nil and present-empty media hint, unknown state, real date and timezone bounds, positive arbitrarily long refresh, idle omission, foreign extensions, malformed XML and lexical spans adjacent to a sentinel or another message. Check parsed snapshots against source reuse, typed SIP body copy and a short then exact caller buffer. No messaging peer or timer is needed.
