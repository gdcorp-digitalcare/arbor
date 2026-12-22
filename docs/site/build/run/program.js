async function main() {
  let page = 1;
  let allOrders = [];
  while (true) {
    const { next, orders } = await tools.orders_page({ page });
    allOrders = allOrders.concat(orders);
    if (next === null) break;
    page = next;
  }
  const customerTotals = {};
  for (const order of allOrders) {
    const id = order.customer;
    customerTotals[id] = (customerTotals[id] || 0) + order.total;
  }
  const sorted = Object.entries(customerTotals).sort((a, b) => b[1] - a[1]).slice(0, 3);
  const result = await Promise.all(sorted.map(async ([id, total]) => {
    const { name } = await tools.customer_get({ id });
    return { name, total };
  }));
  return result;
}
