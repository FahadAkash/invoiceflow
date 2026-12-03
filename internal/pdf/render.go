package pdf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-pdf/fpdf"
	"github.com/hibiken/asynq"
	"github.com/skip2/go-qrcode"

	"invoiceflow/internal/domain"
	"invoiceflow/internal/queue"
	"invoiceflow/internal/store"
	"invoiceflow/internal/store/objectstore"
)

// ValidationLink builds the MyInvois-style QR verification URL from post-acceptance identifiers.
func ValidationLink(docUUID, longID string) string {
	return fmt.Sprintf("https://myinvois.hasil.gov.my/%s/share/%s", docUUID, longID)
}

// Render generates a PDF invoice embedding LHDN UUID, LongID, line items, totals, and QR code.
func Render(inv domain.Invoice) ([]byte, error) {
	if inv.Canonical == nil {
		return nil, fmt.Errorf("invoice %s missing canonical data", inv.ID)
	}
	if inv.LHDNDocumentUUID == "" || inv.LHDNLongID == "" {
		return nil, fmt.Errorf("invoice %s missing LHDN identifiers", inv.ID)
	}

	qrPNG, err := qrcode.Encode(ValidationLink(inv.LHDNDocumentUUID, inv.LHDNLongID), qrcode.Medium, 160)
	if err != nil {
		return nil, err
	}

	doc := fpdf.New("P", "mm", "A4", "")
	doc.AddPage()

	doc.SetFont("Helvetica", "B", 16)
	doc.Cell(140, 10, "e-Invoice (Synthetic Demo - Mock LHDN)")
	doc.Ln(8)

	doc.SetFont("Helvetica", "", 10)
	doc.Cell(140, 6, fmt.Sprintf("Invoice Number: %s   |   Type: %s", inv.Canonical.InvoiceNumber, inv.DocumentType))
	doc.Ln(5)
	doc.Cell(140, 6, fmt.Sprintf("Issue Date: %s   |   Currency: %s", inv.Canonical.IssueDate, inv.Canonical.Currency))
	doc.Ln(5)
	doc.Cell(140, 6, fmt.Sprintf("Supplier: %s (TIN: %s)", inv.Canonical.Supplier.Name, inv.Canonical.Supplier.TIN))
	doc.Ln(5)
	doc.Cell(140, 6, fmt.Sprintf("Customer: %s (TIN: %s)", inv.Canonical.Customer.Name, inv.Canonical.Customer.TIN))
	doc.Ln(5)
	doc.Cell(140, 6, fmt.Sprintf("LHDN UUID: %s", inv.LHDNDocumentUUID))
	doc.Ln(5)
	doc.Cell(140, 6, fmt.Sprintf("LHDN Long ID: %s", inv.LHDNLongID))
	doc.Ln(10)

	// QR code in top-right corner
	opt := fpdf.ImageOptions{ImageType: "PNG", ReadDpi: true}
	doc.RegisterImageOptionsReader("qr", opt, bytes.NewReader(qrPNG))
	doc.ImageOptions("qr", 162, 12, 32, 32, false, opt, 0, "")

	// Line items table
	doc.SetFont("Helvetica", "B", 10)
	doc.CellFormat(15, 7, "#", "1", 0, "C", false, 0, "")
	doc.CellFormat(75, 7, "Description", "1", 0, "L", false, 0, "")
	doc.CellFormat(20, 7, "Qty", "1", 0, "R", false, 0, "")
	doc.CellFormat(25, 7, "Unit Price", "1", 0, "R", false, 0, "")
	doc.CellFormat(25, 7, "Tax", "1", 0, "R", false, 0, "")
	doc.CellFormat(30, 7, "Line Total", "1", 1, "R", false, 0, "")

	doc.SetFont("Helvetica", "", 9)
	for _, ln := range inv.Canonical.Lines {
		doc.CellFormat(15, 6, fmt.Sprintf("%d", ln.LineNo), "1", 0, "C", false, 0, "")
		doc.CellFormat(75, 6, ln.Description, "1", 0, "L", false, 0, "")
		doc.CellFormat(20, 6, ln.Quantity, "1", 0, "R", false, 0, "")
		doc.CellFormat(25, 6, ln.UnitPrice, "1", 0, "R", false, 0, "")
		doc.CellFormat(25, 6, ln.TaxAmount, "1", 0, "R", false, 0, "")
		doc.CellFormat(30, 6, ln.LineTotal, "1", 1, "R", false, 0, "")
	}

	doc.Ln(6)
	doc.SetFont("Helvetica", "B", 10)
	doc.Cell(190, 6, fmt.Sprintf("Net: %s   |   Tax: %s   |   Gross Payable: %s %s",
		inv.Canonical.Totals.Net, inv.Canonical.Totals.Tax, inv.Canonical.Totals.Gross, inv.Canonical.Currency))

	var buf bytes.Buffer
	if err := doc.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type Handler struct {
	Repo    store.Repository
	Objects objectstore.ObjectStore
}

func (h *Handler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p queue.InvoicePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return fmt.Errorf("decode pdf payload: %w", asynq.SkipRetry)
	}
	return h.HandleInvoice(ctx, p.InvoiceID)
}

func (h *Handler) HandleInvoice(ctx context.Context, invoiceID string) error {
	inv, err := h.Repo.GetInvoice(ctx, invoiceID, nil)
	if err != nil {
		return err
	}
	if inv.Status != domain.StatusAccepted || inv.PDFStatus == "DONE" {
		return nil
	}
	pdfBytes, err := Render(inv)
	if err != nil {
		_ = h.Repo.UpdatePDFResult(ctx, inv.ID, "FAILED", "")
		return err
	}
	key := fmt.Sprintf("pdf/%s/%s/%s.pdf", inv.EntityID, inv.ID, inv.UBLHash)
	if err := h.Objects.Put(ctx, key, pdfBytes, "application/pdf"); err != nil {
		return err
	}
	return h.Repo.UpdatePDFResult(ctx, inv.ID, "DONE", key)
}
