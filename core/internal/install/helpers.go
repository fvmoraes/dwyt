package install

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const maxMetadataBytes = 2 << 20

// httpClient é o client HTTP compartilhado pelos installers. Todos os
// downloads (scripts curtos do install.sh upstream, DMGs de centenas de MB,
// AppImages do Obsidian) precisam de um teto. Sem timeout, uma rede ruim
// segura o install indefinidamente e o wizard fica preso em "installing".
var httpClient = &http.Client{
	Timeout: 5 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Metadata must come directly from the API. Only release downloads
		// need a redirect to GitHub's signed asset URLs.
		if len(via) == 0 || len(via) >= 10 || via[0].URL.Host != "github.com" {
			return fmt.Errorf("unexpected installer redirect")
		}
		if req.URL.Scheme == "https" && req.URL.User == nil {
			switch req.URL.Host {
			case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
				return nil
			}
		}
		return fmt.Errorf("untrusted release redirect")
	},
}

// openDownload returns a successful response. Callers must bound the actual
// bytes read as well: Content-Length may be absent.
func openDownload(rawURL string, limit int64) (*http.Response, error) {
	return openDownloadWith(rawURL, limit, httpClient)
}

func openDownloadWith(rawURL string, limit int64, client *http.Client) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, fmt.Errorf("refusing insecure installer URL")
	}
	switch req.URL.Host {
	case "api.github.com", "github.com", "raw.githubusercontent.com", "pypi.org":
	default:
		return nil, fmt.Errorf("untrusted installer host %q", req.URL.Host)
	}
	req.Header.Set("User-Agent", "dwyt-installer")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		resp.Body.Close()
		return nil, fmt.Errorf("invalid download: HTTP %d, length %d (max %d)", resp.StatusCode, resp.ContentLength, limit)
	}
	return resp, nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download exceeds %d bytes", limit)
	}
	return data, nil
}

func fetchBytes(url string, limit int64) ([]byte, error) {
	resp, err := openDownload(url, limit)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := readBounded(resp.Body, limit)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength >= 0 && int64(len(data)) != resp.ContentLength {
		return nil, fmt.Errorf("download length mismatch")
	}
	return data, nil
}

// fetch baixa o corpo de uma URL como string. Vazio se falhar — chamadores
// devem checar se a string é vazia antes de seguir. Recusa esquemas que não
// sejam HTTPS: scripts de install são canalizados para o shell, então um
// downgrade para HTTP (MITM) seria um vetor de execução de código.
func fetch(url string) string {
	body, err := fetchBytes(url, maxMetadataBytes)
	if err != nil {
		return ""
	}
	return string(body)
}

// copyExecutable copia src para dst preservando permissão executável e
// criando os diretórios pai necessários.
//
// A escrita é atômica: o conteúdo vai primeiro para um arquivo temporário no
// mesmo diretório e só então é renomeado por cima do destino. Isso evita o
// ETXTBSY ("text file busy") do Linux ao reinstalar um binário que está em
// execução (ex.: o dwyt-obsidian-mcp rodando) — o rename troca a entrada do
// diretório sem abrir/truncar o inode em uso pelo processo ativo.
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".dwyt-"+filepath.Base(dst)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// Em qualquer caminho de erro, não deixa o temporário órfão.
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0755); err != nil {
		return err
	}
	// Rename atômico no mesmo diretório: substitui o destino sem tocar no inode
	// que um processo em execução possa estar mapeando.
	return os.Rename(tmpName, dst)
}

// sameFile retorna true quando dois paths apontam para o mesmo arquivo após
// resolução de paths absolutos. Usado para evitar self-copy.
func sameFile(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	return aa == bb
}

// canWriteDir testa se o processo atual pode criar arquivos em dir, sem
// efeitos colaterais persistentes.
func canWriteDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".dwyt-write-probe-*")
	if err != nil {
		return false
	}
	err = f.Close()
	return os.Remove(f.Name()) == nil && err == nil
}
