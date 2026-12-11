package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func exampleSpectralTIFF(label string) []byte {
	packet := ""
	entries := 9
	if label != "" {
		packet = `<?xpacket begin=""?><x:xmpmeta xmlns:x="adobe:ns:meta/">` +
			`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
			`<rdf:Description xmlns:Camera="http://pix4d.com/camera/1.0/" Camera:BandName="` + label + `"/>` +
			`</rdf:RDF></x:xmpmeta><?xpacket end="w"?>`
		entries++
	}
	pixelOffset := 8 + 2 + entries*12 + 4
	xmpOffset := pixelOffset + 2
	data := make([]byte, xmpOffset+len(packet))
	copy(data, "II")
	order := binary.LittleEndian
	order.PutUint16(data[2:], 42)
	order.PutUint32(data[4:], 8)
	order.PutUint16(data[8:], uint16(entries))
	offset := 10
	entry := func(tag, kind uint16, count, value uint32) {
		order.PutUint16(data[offset:], tag)
		order.PutUint16(data[offset+2:], kind)
		order.PutUint32(data[offset+4:], count)
		order.PutUint32(data[offset+8:], value)
		offset += 12
	}
	entry(256, 3, 1, 1)                   // ImageWidth
	entry(257, 3, 1, 1)                   // ImageLength
	entry(258, 3, 1, 16)                  // BitsPerSample
	entry(259, 3, 1, 1)                   // Compression
	entry(262, 3, 1, 1)                   // PhotometricInterpretation
	entry(273, 4, 1, uint32(pixelOffset)) // StripOffsets
	entry(277, 3, 1, 1)                   // SamplesPerPixel
	entry(278, 3, 1, 1)                   // RowsPerStrip
	entry(279, 4, 1, 2)                   // StripByteCounts
	if packet != "" {
		entry(700, 1, uint32(len(packet)), uint32(xmpOffset))
		copy(data[xmpOffset:], packet)
	}
	order.PutUint16(data[pixelOffset:], 1024)
	return data
}

func TestSpectralXMPRequiresODMBandMetadata(t *testing.T) {
	packet, err := readSpectralTIFFXMP(bytes.NewReader(exampleSpectralTIFF("Red Edge")))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, text, want string
	}{
		{"camera attribute", string(packet), "RedEdge"},
		{"camera element", strings.Replace(string(packet), ` Camera:BandName="Red Edge"/>`, `><Camera:BandName>Green</Camera:BandName></rdf:Description>`, 1), "Green"},
		{"unsupported name", strings.Replace(string(packet), "Red Edge", "Near Infrared", 1), ""},
		{"unsupported prefix", strings.ReplaceAll(string(packet), "Camera", "camera"), ""},
		{"conflicting labels", strings.Replace(string(packet), `Camera:BandName="Red Edge"/>`, `Camera:BandName="Red Edge"><Camera:BandName>Red</Camera:BandName></rdf:Description>`, 1), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := spectralXMPBand([]byte(tt.text))
			if got != tt.want || (err == nil) != (tt.want != "") {
				t.Fatalf("spectralXMPBand() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if _, err := readSpectralTIFFXMP(bytes.NewReader(packet)); err == nil {
		t.Fatal("an XMP packet alone is not a TIFF")
	}
}

func TestValidateSpectralOrthophoto(t *testing.T) {
	payload := func(bands ...string) []byte {
		return []byte(fmt.Sprintf(`{"driverShortName":"GTiff","size":[300,200],"bands":[%s]}`, strings.Join(bands, ",")))
	}
	const red = `{"description":"Red","colorInterpretation":"Red"}`
	const green = `{"description":"Green","colorInterpretation":"Green"}`
	const nir = `{"description":"NIR","colorInterpretation":"Undefined"}`
	const redEdge = `{"description":"RedEdge","colorInterpretation":"Gray"}`
	const alpha = `{"colorInterpretation":"Alpha"}`
	for _, valid := range [][]byte{payload(red, green, nir, redEdge), payload(red, green, nir, redEdge, alpha)} {
		if err := validateSpectralOrthophoto(valid); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range [][]byte{
		payload(red, green, nir, alpha),
		payload(red, green, nir, redEdge, red, alpha),
		payload(red, green, nir, `{"description":"NIR","colorInterpretation":"Alpha"}`),
		payload(red, green, nir, `{"colorInterpretation":"Gray"}`),
	} {
		if err := validateSpectralOrthophoto(invalid); err == nil {
			t.Errorf("accepted invalid orthophoto metadata %s", invalid)
		}
	}
}
