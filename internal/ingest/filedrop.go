package ingest

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"invoiceflow/internal/domain"
)

// IngestNDJSON streams newline-delimited JSON source records through IngestBatch.
func (s *Service) IngestNDJSON(ctx context.Context, entityID, sourceSystem, batchRef string, r io.Reader) (BatchResponse, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var recs []BatchRecord
	idx := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		idx++
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			return BatchResponse{}, fmt.Errorf("line %d invalid JSON: %w", idx, err)
		}
		txnID, _ := obj["txnId"].(string)
		if txnID == "" {
			txnID, _ = obj["billDocNo"].(string)
		}
		if txnID == "" {
			txnID = fmt.Sprintf("%s-line-%d", batchRef, idx)
		}
		payload := json.RawMessage(line)
		if inner, ok := obj["payload"]; ok {
			if pb, err := json.Marshal(inner); err == nil {
				payload = pb
			}
		}
		recs = append(recs, BatchRecord{TxnID: txnID, Payload: payload})
	}
	if err := scanner.Err(); err != nil {
		return BatchResponse{}, err
	}
	req := BatchRequest{
		EntityID:     entityID,
		SourceSystem: sourceSystem,
		BatchRef:     batchRef,
		DocumentType: domain.DocTypeInvoice,
		Records:      recs,
	}
	raw, _ := json.Marshal(req)
	_, resp, err := s.IngestBatch(ctx, "", raw, req)
	return resp, err
}

// IngestCSV parses CSV rows into SAP-shaped payloads and streams them through IngestBatch.
func (s *Service) IngestCSV(ctx context.Context, entityID, sourceSystem, batchRef string, r io.Reader) (BatchResponse, error) {
	cr := csv.NewReader(r)
	rows, err := cr.ReadAll()
	if err != nil {
		return BatchResponse{}, err
	}
	if len(rows) < 2 {
		return BatchResponse{}, fmt.Errorf("csv requires header and at least one row")
	}
	header := rows[0]
	col := make(map[string]int, len(header))
	for i, h := range header {
		col[strings.TrimSpace(h)] = i
	}
	get := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	var recs []BatchRecord
	for i, row := range rows[1:] {
		txnID := get(row, "txnId")
		if txnID == "" {
			txnID = fmt.Sprintf("%s-row-%d", batchRef, i+1)
		}
		qty, _ := strconv.Atoi(get(row, "qty"))
		if qty == 0 {
			qty = 1
		}
		payloadObj := map[string]any{
			"billDocNo":   get(row, "billDocNo"),
			"custId":      get(row, "custId"),
			"custTin":     get(row, "custTin"),
			"custName":    get(row, "custName"),
			"postingDate": get(row, "postingDate"),
			"curr":        get(row, "curr"),
			"items": []map[string]any{
				{
					"text":    get(row, "text"),
					"qty":     qty,
					"price":   get(row, "price"),
					"taxCode": get(row, "taxCode"),
				},
			},
		}
		pb, _ := json.Marshal(payloadObj)
		recs = append(recs, BatchRecord{TxnID: txnID, Payload: pb})
	}
	req := BatchRequest{
		EntityID:     entityID,
		SourceSystem: sourceSystem,
		BatchRef:     batchRef,
		DocumentType: domain.DocTypeInvoice,
		Records:      recs,
	}
	raw, _ := json.Marshal(req)
	_, resp, err := s.IngestBatch(ctx, "", raw, req)
	return resp, err
}

// ProcessDropDirectory scans a local drop folder for .ndjson/.json/.csv files and archives processed ones.
func (s *Service) ProcessDropDirectory(ctx context.Context, dir, entityID, sourceSystem string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	processed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".ndjson" && ext != ".csv" {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		f, err := os.Open(fullPath)
		if err != nil {
			continue
		}
		batchRef := strings.TrimSuffix(entry.Name(), ext)
		if ext == ".csv" {
			_, err = s.IngestCSV(ctx, entityID, sourceSystem, batchRef, f)
		} else {
			_, err = s.IngestNDJSON(ctx, entityID, sourceSystem, batchRef, f)
		}
		_ = f.Close()
		if err == nil {
			processed++
			doneDir := filepath.Join(dir, "processed")
			_ = os.MkdirAll(doneDir, 0o755)
			_ = os.Rename(fullPath, filepath.Join(doneDir, entry.Name()))
		}
	}
	return processed, nil
}
