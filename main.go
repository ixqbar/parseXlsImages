package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	flag "github.com/spf13/pflag"

	"github.com/chai2010/webp"
	"github.com/xuri/excelize/v2"
)

var dedupMap sync.Map // md5 => filename（去重缓存）

// 并行任务通道
type picTask struct {
	row     int
	col     int
	img     image.Image
	rawData []byte
	origExt string
}

// ------------------------ 主函数 ------------------------

func main() {
	// ----- 命令行参数 -----
	excelFile := flag.String("excel", "", "Excel 文件路径（必填）")
	webpFlag := flag.Bool("webp", true, "是否将图片转换为 WebP（默认true）")
	outDir := flag.String("out", "images", "输出目录")

	flag.Parse()

	// ----- 文件校验 -----
	if excelFile == nil || *excelFile == "" {
		flag.Usage()
		os.Exit(1)
	}
	if _, err := os.Stat(*excelFile); os.IsNotExist(err) {
		fmt.Printf("错误: Excel 文件不存在: %s\n", *excelFile)
		return
	}

	useWebP := *webpFlag
	saveDir := *outDir
	os.MkdirAll(saveDir, 0777)

	// ----- 打开 Excel -----
	f, err := excelize.OpenFile(*excelFile)
	if err != nil {
		fmt.Printf("打开 Excel 文件失败: %v\n", err)
		return
	}
	sheet := f.GetSheetName(0)

	// 读取总行列数
	rows, err := f.GetRows(sheet)
	if err != nil {
		panic(err)
	}
	maxRow := len(rows)
	maxCol := detectMaxCol(rows)

	taskCh := make(chan picTask, 100)
	result := map[string]string{}
	var resultMu sync.Mutex
	var wg sync.WaitGroup

	// ----- 并行 Worker -----
	numWorkers := 8
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range taskCh {
				filename := saveImage(t, saveDir, useWebP)
				if filename == "" {
					continue
				}
				key := fmt.Sprintf("%d_%d", t.row, t.col)
				resultMu.Lock()
				result[key] = filename
				resultMu.Unlock()
			}
		}()
	}

	// ----- 遍历单元格 -----
	for r := 1; r <= maxRow; r++ {
		for c := 1; c <= maxCol; c++ {
			cell := toCell(c, r)
			pics, err := f.GetPictures(sheet, cell)
			if err != nil || len(pics) == 0 {
				continue
			}
			for _, p := range pics {
				img, ext, err := decodeImage(p.File)
				if err != nil {
					fmt.Println("decode error:", err)
					continue
				}

				taskCh <- picTask{
					row:     r,
					col:     c,
					img:     img,
					rawData: p.File,
					origExt: ext,
				}
			}
		}
	}

	close(taskCh)
	wg.Wait()

	// ----- 生成排序 JSON -----
	jsonData, _ := MarshalMapSorted(result)
	os.WriteFile("image_map.json", jsonData, 0666)

	fmt.Println("\n图片处理完成 → image_map.json 已生成")
}

// ------------------------ 图片保存（含去重） ------------------------

func saveImage(t picTask, saveDir string, useWebP bool) string {
	var encoded []byte
	var ext string

	if useWebP {
		// ----- WebP 编码 -----
		// 创建一张空白的、RGBA 格式 的新图像
		rgba := image.NewRGBA(t.img.Bounds())
		// 把原图绘制到 RGBA 上
		draw.Draw(rgba, rgba.Bounds(), t.img, image.Point{}, draw.Src)

		buf := &bytes.Buffer{}
		options := &webp.Options{
			Lossless: false,
			Quality:  75,
		}
		if err := webp.Encode(buf, rgba, options); err != nil {
			fmt.Println("webp encode error:", err)
			return ""
		}
		encoded = buf.Bytes()
		ext = "webp"
	} else {
		// ----- 保留原图 -----
		encoded = t.rawData
		ext = t.origExt
	}

	// ----- 去重 -----
	md5sum := md5Hash(encoded)

	if v, ok := dedupMap.Load(md5sum); ok {
		return v.(string)
	}

	// 新文件 → 写入磁盘
	filename := md5sum + "." + ext
	outPath := filepath.Join(saveDir, filename)
	if err := os.WriteFile(outPath, encoded, 0666); err != nil {
		fmt.Println("write file error:", err)
		return ""
	}

	dedupMap.Store(md5sum, filename)
	return filename
}

// ------------------------ 工具：按行列排序 JSON ------------------------

func MarshalMapSorted(m map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		a := strings.Split(keys[i], "_")
		b := strings.Split(keys[j], "_")
		ar, _ := strconv.Atoi(a[0])
		ac, _ := strconv.Atoi(a[1])
		br, _ := strconv.Atoi(b[0])
		bc, _ := strconv.Atoi(b[1])
		if ar != br {
			return ar < br
		}
		return ac < bc
	})

	buf := bytes.Buffer{}
	buf.WriteString("{")
	for i, k := range keys {
		v, _ := json.Marshal(m[k])
		buf.WriteString(fmt.Sprintf("%q:%s", k, v))
		if i != len(keys)-1 {
			buf.WriteString(",")
		}
	}
	buf.WriteString("}")
	return buf.Bytes(), nil
}

// ------------------------ 工具：图片解码 ------------------------

func decodeImage(data []byte) (image.Image, string, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err == nil {
		return img, format, nil
	}

	// fallback: 手动判断头
	if len(data) >= 3 && data[0] == 0xFF {
		img, err := jpeg.Decode(bytes.NewReader(data))
		return img, "jpg", err
	}
	if len(data) >= 4 && data[1] == 0x50 {
		img, err := png.Decode(bytes.NewReader(data))
		return img, "png", err
	}

	return nil, "", fmt.Errorf("unsupported image")
}

// ------------------------ 工具：杂项 ------------------------

func detectMaxCol(rows [][]string) int {
	max := 0
	for _, row := range rows {
		if len(row) > max {
			max = len(row)
		}
	}
	return max
}

func md5Hash(data []byte) string {
	h := md5.Sum(data)
	return hex.EncodeToString(h[:])
}

func toColumnName(col int) string {
	res := ""
	for col > 0 {
		col--
		res = string('A'+(col%26)) + res
		col /= 26
	}
	return res
}

func toCell(col, row int) string {
	return fmt.Sprintf("%s%d", toColumnName(col), row)
}
