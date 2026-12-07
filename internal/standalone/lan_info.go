package standalone

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// LANInfo describes reachable LAN gateway URLs, client setup snippets, and a QR SVG.
type LANInfo struct {
	LANEnabled bool              `json:"lan_enabled"`
	DataAddr   string            `json:"data_addr"`
	PrimaryURL string            `json:"primary_url"`
	URLs       []string          `json:"urls"`
	Snippets   map[string]string `json:"snippets"`
	QRSVG      string            `json:"qr_svg"`
}

func (a *App) BuildLANInfo() LANInfo {
	port := "18080"
	if u, err := url.Parse(a.dataURL); err == nil && u.Port() != "" {
		port = u.Port()
	} else if _, p, err := net.SplitHostPort(a.cfg.DataAddr); err == nil && p != "" {
		port = p
	}
	ips := discoverLANIPv4()
	urls := make([]string, 0, len(ips)+1)
	for _, ip := range ips {
		urls = append(urls, fmt.Sprintf("http://%s:%s", ip, port))
	}
	primary := fmt.Sprintf("http://127.0.0.1:%s", port)
	if len(urls) > 0 {
		primary = urls[0]
	} else {
		urls = append(urls, primary)
	}
	snippets := map[string]string{
		"openai":      fmt.Sprintf("OPENAI_BASE_URL=%s/v1\nOPENAI_API_KEY=<your-zamap-key>", primary),
		"claude_code": fmt.Sprintf("ANTHROPIC_BASE_URL=%s\nANTHROPIC_AUTH_TOKEN=<your-zamap-key>", primary),
		"gemini_cli":  fmt.Sprintf("GOOGLE_GEMINI_BASE_URL=%s\nGEMINI_API_KEY=<your-zamap-key>", primary),
		"mcp":         fmt.Sprintf("%s/mcp", primary),
	}
	return LANInfo{
		LANEnabled: a.cfg.AllowLANListen,
		DataAddr:   a.cfg.DataAddr,
		PrimaryURL: primary,
		URLs:       urls,
		Snippets:   snippets,
		QRSVG:      RenderQRSVG(primary),
	}
}

func discoverLANIPv4() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP == nil {
			continue
		}
		v4 := ipNet.IP.To4()
		if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsMulticast() {
			continue
		}
		s := v4.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func (s *adminService) handleLANInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, _ *http.Request, _ adminSession) {
		writeJSON(w, http.StatusOK, s.app.BuildLANInfo())
	}, false)
}

// --- Pure Go ISO/IEC 18004 Byte-mode QR Code SVG renderer (Versions 1..6, ECC-L) ---

type qrVersionSpec struct {
	version    int
	size       int
	dataBytes  int
	ecBytes    int
	alignCoord int // 0 for version 1
}

var qrSpecs = []qrVersionSpec{
	{version: 1, size: 21, dataBytes: 19, ecBytes: 7, alignCoord: 0},
	{version: 2, size: 25, dataBytes: 34, ecBytes: 10, alignCoord: 18},
	{version: 3, size: 29, dataBytes: 55, ecBytes: 15, alignCoord: 22},
	{version: 4, size: 33, dataBytes: 80, ecBytes: 20, alignCoord: 26},
	{version: 5, size: 37, dataBytes: 108, ecBytes: 26, alignCoord: 30},
	{version: 6, size: 41, dataBytes: 136, ecBytes: 18, alignCoord: 34}, // single-block approximation cap below uses v1..v5
}

// RenderQRSVG encodes text as a scannable QR Code SVG string (pure Go, zero deps).
func RenderQRSVG(text string) string {
	data := []byte(text)
	if len(data) > 106 {
		data = data[:106]
	}
	spec := qrSpecs[4]
	for i := 0; i < 5; i++ {
		// 4 bits mode + 8 bits len + 8*N bits data + 4 bits terminator <= dataBytes*8
		if len(data)+2 <= qrSpecs[i].dataBytes {
			spec = qrSpecs[i]
			break
		}
	}
	matrix := encodeQRMatrix(data, spec)
	return renderMatrixSVG(matrix)
}

func encodeQRMatrix(data []byte, spec qrVersionSpec) [][]bool {
	// Build bit stream: Byte mode (0100), 8-bit length, payload, terminator, pad bytes.
	var bits []bool
	appendBits := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, ((val>>i)&1) == 1)
		}
	}
	appendBits(0b0100, 4)
	appendBits(len(data), 8)
	for _, b := range data {
		appendBits(int(b), 8)
	}
	capBits := spec.dataBytes * 8
	for i := 0; i < 4 && len(bits) < capBits; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	padBytes := []byte{0xEC, 0x11}
	for p := 0; len(bits) < capBits; p++ {
		appendBits(int(padBytes[p%2]), 8)
	}

	codewords := make([]byte, spec.dataBytes)
	for i := 0; i < spec.dataBytes; i++ {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i*8+j] {
				b |= 1 << (7 - j)
			}
		}
		codewords[i] = b
	}
	ec := rsComputeEC(codewords, spec.ecBytes)
	all := append(codewords, ec...)

	n := spec.size
	mat := make([][]bool, n)
	used := make([][]bool, n)
	for i := range mat {
		mat[i] = make([]bool, n)
		used[i] = make([]bool, n)
	}
	setFunc := func(r, c int, v bool) {
		if r >= 0 && r < n && c >= 0 && c < n {
			mat[r][c] = v
			used[r][c] = true
		}
	}
	drawFinder := func(r0, c0 int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				r, c := r0+dr, c0+dc
				if r < 0 || r >= n || c < 0 || c >= n {
					continue
				}
				dark := (dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6) &&
					(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
				setFunc(r, c, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, n-7)
	drawFinder(n-7, 0)

	if spec.alignCoord > 0 {
		ac := spec.alignCoord
		for dr := -2; dr <= 2; dr++ {
			for dc := -2; dc <= 2; dc++ {
				dark := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
				setFunc(ac+dr, ac+dc, dark)
			}
		}
	}
	for i := 8; i < n-8; i++ {
		setFunc(6, i, i%2 == 0)
		setFunc(i, 6, i%2 == 0)
	}
	// Dark module
	setFunc(n-8, 8, true)

	// Reserve format info areas
	for i := 0; i < 9; i++ {
		if !used[8][i] {
			used[8][i] = true
		}
		if !used[i][8] {
			used[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		used[8][n-1-i] = true
		used[n-1-i][8] = true
	}

	// Place data + EC bits in zigzag upward/downward columns with mask 0 ((r+c)%2 == 0).
	bitIdx := 0
	totalBits := len(all) * 8
	up := true
	for col := n - 1; col >= 1; col -= 2 {
		if col == 6 {
			col--
		}
		for step := 0; step < n; step++ {
			r := step
			if up {
				r = n - 1 - step
			}
			for dx := 0; dx < 2; dx++ {
				c := col - dx
				if used[r][c] {
					continue
				}
				var bit bool
				if bitIdx < totalBits {
					bit = ((all[bitIdx/8] >> (7 - (bitIdx % 8))) & 1) == 1
					bitIdx++
				}
				if (r+c)%2 == 0 {
					bit = !bit
				}
				mat[r][c] = bit
			}
		}
		up = !up
	}

	// Format info for ECC Level L (01) + Mask 0 (000) -> 0b111011111000100 (0x77C4)
	const fmtBits = 0x77C4
	fBit := func(i int) bool { return ((fmtBits >> (14 - i)) & 1) == 1 }
	// Around top-left
	coords1 := [15][2]int{
		{8, 0}, {8, 1}, {8, 2}, {8, 3}, {8, 4}, {8, 5}, {8, 7}, {8, 8},
		{7, 8}, {5, 8}, {4, 8}, {3, 8}, {2, 8}, {1, 8}, {0, 8},
	}
	for i, pt := range coords1 {
		mat[pt[0]][pt[1]] = fBit(i)
	}
	// Around bottom-left and top-right
	for i := 0; i < 7; i++ {
		mat[n-1-i][8] = fBit(i)
	}
	for i := 0; i < 8; i++ {
		mat[8][n-8+i] = fBit(7 + i)
	}
	return mat
}

func gfMul(a, b byte) byte {
	var res byte
	for b > 0 {
		if b&1 != 0 {
			res ^= a
		}
		hi := a & 0x80
		a <<= 1
		if hi != 0 {
			a ^= 0x1D
		}
		b >>= 1
	}
	return res
}

func rsComputeEC(data []byte, ecLen int) []byte {
	gen := []byte{1}
	root := byte(1)
	for i := 0; i < ecLen; i++ {
		next := make([]byte, len(gen)+1)
		for j := range gen {
			next[j] ^= gen[j]
			next[j+1] ^= gfMul(gen[j], root)
		}
		gen = next
		root = gfMul(root, 2)
	}
	rem := make([]byte, ecLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		for j := 0; j < ecLen; j++ {
			rem[j] ^= gfMul(gen[j+1], factor)
		}
	}
	return rem
}

func renderMatrixSVG(mat [][]bool) string {
	n := len(mat)
	quiet := 4
	total := n + quiet*2
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" shape-rendering="crispEdges">`, total, total)
	fmt.Fprintf(&sb, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	sb.WriteString(`<path fill="#111111" d="`)
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if mat[r][c] {
				fmt.Fprintf(&sb, "M%d,%dh1v1h-1z", c+quiet, r+quiet)
			}
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String()
}
