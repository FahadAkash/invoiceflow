import http from "k6/http";
import { check } from "k6";

export const options = {
  scenarios: {
    burst_ingest: {
      executor: "constant-arrival-rate",
      rate: 50,
      timeUnit: "1s",
      duration: "30s",
      preAllocatedVUs: 20,
      maxVUs: 50
    }
  }
};

const BASE = __ENV.API_URL || "http://localhost:8080";
const TOKEN = __ENV.JWT_TOKEN || "";

export default function () {
  const id = `${__VU}-${__ITER}`;
  const payload = JSON.stringify({
    entityId: "6f1d2c9e-0000-4000-8000-000000000001",
    sourceSystem: "SAP",
    batchRef: `K6-${id}`,
    documentType: "INVOICE",
    records: [
      {
        txnId: `K6-TXN-${id}`,
        payload: {
          billDocNo: `INV-K6-${id}`,
          custId: "C102",
          custTin: "IG0000000001",
          postingDate: "20261202",
          curr: "MYR",
          items: [{ text: "Postpaid plan", qty: 1, price: "100.00", taxCode: "SST6" }]
        }
      }
    ]
  });

  const res = http.post(`${BASE}/api/v1/invoices:batch`, payload, {
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${TOKEN}`
    }
  });
  check(res, { "accepted 202": (r) => r.status === 202 });
}
