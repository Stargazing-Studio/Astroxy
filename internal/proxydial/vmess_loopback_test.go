package proxydial

// This file provides a minimal in-process VMess AEAD *server* used only by
// TestVMessAEADLoopback to prove the client's wire format is correct. It is not
// linked into production binaries in any meaningful way (only reachable from
// tests) but lives in the proxydial package so the test can reuse the client's
// private KDF / sealing helpers to build the server side.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
)

// vmessAEADLoopbackServer reads a client-sealed AEAD header from c, decrypts it
// using the same KDF construction as the client (proving the constants / paths
// match), then sends a minimal AEAD response header and relays the body
// chunk-stream by decrypting each request chunk and re-encrypting the payload
// into a response chunk.
//
// On any AEAD-Open failure it returns an error, which the test reports.
func vmessAEADLoopbackServer(c net.Conn, cmdKey [16]byte) error {
	// --- Read + decrypt the request header (authID + length + nonce + payload).
	var authID [16]byte
	if _, err := io.ReadFull(c, authID[:]); err != nil {
		return fmt.Errorf("read authID: %w", err)
	}
	var sealedLen [18]byte
	if _, err := io.ReadFull(c, sealedLen[:]); err != nil {
		return fmt.Errorf("read sealed len: %w", err)
	}
	var connectionNonce [8]byte
	if _, err := io.ReadFull(c, connectionNonce[:]); err != nil {
		return fmt.Errorf("read nonce: %w", err)
	}

	// Length block: KDF16(cmdKey, lenKey, authID, nonce), KDF(cmdKey, lenIV, authID, nonce)[:12], AAD=authID.
	lenKey := vmessKDF16(cmdKey[:], kdfSaltConstVMessHeaderPayloadLengthAEADKey, string(authID[:]), string(connectionNonce[:]))
	lenIV := vmessKDF(cmdKey[:], kdfSaltConstVMessHeaderPayloadLengthAEADIV, string(authID[:]), string(connectionNonce[:]))[:12]
	lenBlock, err := aes.NewCipher(lenKey)
	if err != nil {
		return err
	}
	lenAEAD, err := cipher.NewGCM(lenBlock)
	if err != nil {
		return err
	}
	plainLen, err := lenAEAD.Open(nil, lenIV, sealedLen[:], authID[:])
	if err != nil {
		return fmt.Errorf("server open len: %w", err)
	}
	if len(plainLen) != 2 {
		return fmt.Errorf("bad len plaintext: %d", len(plainLen))
	}
	payloadLen := int(binary.BigEndian.Uint16(plainLen))
	if payloadLen < 4 {
		return fmt.Errorf("payload too short: %d", payloadLen)
	}

	// Payload block.
	sealedPayload := make([]byte, payloadLen+16)
	if _, err := io.ReadFull(c, sealedPayload); err != nil {
		return fmt.Errorf("read sealed payload: %w", err)
	}
	payKey := vmessKDF16(cmdKey[:], kdfSaltConstVMessHeaderPayloadAEADKey, string(authID[:]), string(connectionNonce[:]))
	payIV := vmessKDF(cmdKey[:], kdfSaltConstVMessHeaderPayloadAEADIV, string(authID[:]), string(connectionNonce[:]))[:12]
	payBlock, err := aes.NewCipher(payKey)
	if err != nil {
		return err
	}
	payAEAD, err := cipher.NewGCM(payBlock)
	if err != nil {
		return err
	}
	headerBody, err := payAEAD.Open(nil, payIV, sealedPayload, authID[:])
	if err != nil {
		return fmt.Errorf("server open payload: %w", err)
	}

	// Parse the header body to recover requestBodyKey/IV + responseAuth.
	// Layout: version(1) + bodyIV(16) + bodyKey(16) + responseAuth(1) + ...
	if len(headerBody) < 1+16+16+1 {
		return fmt.Errorf("header body too short: %d", len(headerBody))
	}
	var requestBodyIV [16]byte
	copy(requestBodyIV[:], headerBody[1:17])
	var requestBodyKey [16]byte
	copy(requestBodyKey[:], headerBody[17:33])
	responseAuth := headerBody[33]

	// --- Send the AEAD response header (4 bytes: responseAuth + 3 zeros).
	respBodyKey := sha256.Sum256(requestBodyKey[:])
	respBodyIV := sha256.Sum256(requestBodyIV[:])
	rk := respBodyKey[:16]
	rv := respBodyIV[:16]

	respPayload := []byte{responseAuth, 0, 0, 0}
	rLenKey := vmessKDF16(rk, kdfSaltConstAEADRespHeaderLenKey)
	rLenIV := vmessKDF(rv, kdfSaltConstAEADRespHeaderLenIV)[:12]
	rLenBlock, err := aes.NewCipher(rLenKey)
	if err != nil {
		return err
	}
	rLenAEAD, err := cipher.NewGCM(rLenBlock)
	if err != nil {
		return err
	}
	var lb [2]byte
	binary.BigEndian.PutUint16(lb[:], uint16(len(respPayload)))
	sealedRespLen := rLenAEAD.Seal(nil, rLenIV, lb[:], nil)

	rPayKey := vmessKDF16(rk, kdfSaltConstAEADRespHeaderPayloadKey)
	rPayIV := vmessKDF(rv, kdfSaltConstAEADRespHeaderPayloadIV)[:12]
	rPayBlock, err := aes.NewCipher(rPayKey)
	if err != nil {
		return err
	}
	rPayAEAD, err := cipher.NewGCM(rPayBlock)
	if err != nil {
		return err
	}
	sealedRespPayload := rPayAEAD.Seal(nil, rPayIV, respPayload, nil)

	out := make([]byte, 0, len(sealedRespLen)+len(sealedRespPayload))
	out = append(out, sealedRespLen...)
	out = append(out, sealedRespPayload...)
	if _, err := c.Write(out); err != nil {
		return fmt.Errorf("write resp header: %w", err)
	}

	// --- Relay the body chunk-stream.
	// Request body: AEAD keyed by requestBodyKey / IV, counter nonce.
	// Response body: AEAD keyed by respBodyKey[:16] / respBodyIV[:16], counter nonce.
	wb, err := aes.NewCipher(requestBodyKey[:])
	if err != nil {
		return err
	}
	wAEAD, err := cipher.NewGCM(wb)
	if err != nil {
		return err
	}
	rb, err := aes.NewCipher(rk)
	if err != nil {
		return err
	}
	rAEAD, err := cipher.NewGCM(rb)
	if err != nil {
		return err
	}

	// Read one request chunk, decrypt it, echo it back as one response chunk.
	var reqCount uint16
	var respCount uint16

	// Read length block (18B).
	var reqSealedLen [18]byte
	if _, err := io.ReadFull(c, reqSealedLen[:]); err != nil {
		return fmt.Errorf("body: read len: %w", err)
	}
	reqPlainLen, err := wAEAD.Open(nil, chunkNonce(requestBodyIV[:], reqCount), reqSealedLen[:], nil)
	if err != nil {
		return fmt.Errorf("body: open len: %w", err)
	}
	pl := int(binary.BigEndian.Uint16(reqPlainLen))
	if pl == 0 {
		return nil
	}
	// Read payload block.
	reqSealedPayload := make([]byte, pl+16)
	if _, err := io.ReadFull(c, reqSealedPayload); err != nil {
		return fmt.Errorf("body: read payload: %w", err)
	}
	reqPlain, err := wAEAD.Open(nil, chunkNonce(requestBodyIV[:], reqCount), reqSealedPayload, nil)
	if err != nil {
		return fmt.Errorf("body: open payload: %w", err)
	}
	reqCount++

	// Re-encrypt as a response chunk.
	var respLb [2]byte
	binary.BigEndian.PutUint16(respLb[:], uint16(len(reqPlain)))
	sealedRespLen2 := rAEAD.Seal(nil, chunkNonce(rv, respCount), respLb[:], nil)
	sealedRespPayload2 := rAEAD.Seal(nil, chunkNonce(rv, respCount), reqPlain, nil)
	respCount++

	respOut := make([]byte, 0, len(sealedRespLen2)+len(sealedRespPayload2))
	respOut = append(respOut, sealedRespLen2...)
	respOut = append(respOut, sealedRespPayload2...)
	if _, err := c.Write(respOut); err != nil {
		return fmt.Errorf("body: write echo: %w", err)
	}
	return nil
}
