package sip

import "errors"

var errMessageSizeOverflow = errors.New("SIP message size overflows int")

// measureMessageRequestTarget checks the protocol Request-URI restrictions and
// counts the emitted bytes without a destination buffer.
func measureMessageRequestTarget(target uriValue) (int, error) {
	if !target.isBare() {
		return 0, errors.New("SIP request requires a valid bare URI")
	}
	writer := sipURIWriter{countOnly: true}
	switch {
	case target.sip != nil:
		uri := (*sipURI)(target.sip)
		mask, err := uri.validatedProtocolRenderMask(uriProtocolRequest)
		if err != nil {
			return 0, err
		}
		writer = uri.emitURIFields(writer, mask)
	case target.telephone != nil:
		uri := target.telephone
		if err := uri.validateTelephoneProtocol(); err != nil {
			return 0, err
		}
		// Parameter order does not affect the byte count.
		writer = uri.emitTelephoneFields(writer, uri.parameters)
	case target.opaque != nil:
		uri := target.opaque
		if !validAbsoluteOpaqueContent(uri.content) {
			return 0, errors.New("opaque content cannot be written as an absolute SIP URI")
		}
		writer.put(uri.scheme)
		writer.put([]byte(":"))
		writer.put(uri.content)
	}
	if writer.short {
		return 0, errMessageSizeOverflow
	}
	return writer.count, nil
}
